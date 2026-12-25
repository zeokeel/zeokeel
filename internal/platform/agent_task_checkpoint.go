package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 检查点（agent_checkpoint） ----

const checkpointCols = `id, task_id, turn_seq, messages, blackboard, created_at`

func scanCheckpoint(row pgx.Row) (*Checkpoint, error) {
	var cp Checkpoint
	var messages, blackboard []byte
	if err := row.Scan(&cp.ID, &cp.TaskID, &cp.TurnSeq, &messages, &blackboard, &cp.CreatedAt); err != nil {
		return nil, err
	}
	cp.Messages = rawJSON(messages)
	cp.Blackboard = rawJSON(blackboard)
	return &cp, nil
}

// blackboardSnapshotItem 是检查点 blackboard 快照的项结构（黑板最新投影）。
type blackboardSnapshotItem struct {
	Key     string          `json:"key"`
	Kind    string          `json:"kind"`
	Version int             `json:"version"`
	Value   json.RawMessage `json:"value"`
}

func (s *Service) blackboardProjectionTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) ([]BlackboardEntry, error) {
	rows, err := tx.Query(ctx, `SELECT `+blackboardCols+` FROM platform.agent_blackboard
WHERE task_id = $1 AND superseded_by IS NULL ORDER BY key ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("读取黑板投影: %w", err)
	}
	defer rows.Close()
	out := []BlackboardEntry{}
	for rows.Next() {
		e, err := scanBlackboard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// saveCheckpointTx 在事务内保存检查点：要求回合已 done（只保存可安全恢复的位置），
// 同一 (task_id, turn_seq) 幂等更新，并环形覆盖只保留最近 3 个（按 turn_seq 倒序）。
func (s *Service) saveCheckpointTx(ctx context.Context, tx pgx.Tx, in SaveCheckpointInput, at time.Time) (*Checkpoint, error) {
	if in.TaskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if in.TurnSeq < 1 {
		return nil, validationf("turnSeq", reasonInvalid, "turnSeq 必须 ≥ 1")
	}
	msg := bytes.TrimSpace(in.Messages)
	if len(msg) == 0 {
		return nil, validationf("messages", reasonRequired, "messages 必填")
	}
	if !json.Valid(msg) || bytes.Equal(msg, []byte("null")) {
		return nil, validationf("messages", reasonInvalid, "messages 必须是合法 JSON 且非 null")
	}
	if err := s.lockTaskRowTx(ctx, tx, in.TaskID); err != nil {
		return nil, err
	}
	if err := s.ensureTaskNotTerminalTx(ctx, tx, in.TaskID); err != nil {
		return nil, err
	}
	var turnState string
	var callsJSON []byte
	err := tx.QueryRow(ctx, `SELECT state, tool_calls FROM platform.agent_turn_record WHERE task_id = $1 AND seq = $2`, in.TaskID, in.TurnSeq).Scan(&turnState, &callsJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeConflict, "回合 %d 尚未记录，不能写检查点", in.TurnSeq)
	}
	if err != nil {
		return nil, fmt.Errorf("读取回合状态: %w", err)
	}
	if TurnState(turnState) != TurnDone {
		return nil, contract.Errorf(contract.CodeConflict, "回合 %d 尚未完成（当前 %s），不能写检查点", in.TurnSeq, turnState)
	}
	var calls []TurnToolCall
	if len(callsJSON) > 0 {
		if err := json.Unmarshal(callsJSON, &calls); err != nil {
			return nil, fmt.Errorf("解析回合工具调用: %w", err)
		}
	}
	for _, c := range calls {
		if c.SideEffect && !c.HasResult() {
			return nil, contract.Errorf(contract.CodeConflict, "回合 %d 有副作用但结果未记录，不能写检查点（避免恢复时自动重做）", in.TurnSeq)
		}
	}

	// 黑板快照：未给出时自动快照当前最新投影；显式 null 表示不存快照。
	var bbArg any
	var bbRaw json.RawMessage
	if in.Blackboard == nil {
		proj, err := s.blackboardProjectionTx(ctx, tx, in.TaskID)
		if err != nil {
			return nil, err
		}
		snap := make([]blackboardSnapshotItem, 0, len(proj))
		for _, e := range proj {
			snap = append(snap, blackboardSnapshotItem{Key: e.Key, Kind: e.Kind, Version: e.Version, Value: e.Value})
		}
		b, err := json.Marshal(snap)
		if err != nil {
			return nil, fmt.Errorf("编码黑板快照: %w", err)
		}
		bbArg, bbRaw = string(b), rawJSON(b)
	} else {
		trimmed := bytes.TrimSpace(in.Blackboard)
		if len(trimmed) == 0 {
			bbArg, bbRaw = nil, nil
		} else if !json.Valid(trimmed) {
			return nil, validationf("blackboard", reasonInvalid, "blackboard 必须是合法 JSON")
		} else if bytes.Equal(trimmed, []byte("null")) {
			bbArg, bbRaw = nil, nil
		} else {
			bbArg, bbRaw = string(trimmed), rawJSON(trimmed)
		}
	}

	var id uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM platform.agent_checkpoint WHERE task_id = $1 AND turn_seq = $2
ORDER BY created_at DESC, id DESC LIMIT 1`, in.TaskID, in.TurnSeq).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		id = s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_checkpoint (id, task_id, turn_seq, messages, blackboard, created_at)
VALUES ($1, $2, $3, $4::jsonb, $5::jsonb, $6)`, id, in.TaskID, in.TurnSeq, string(msg), bbArg, at); err != nil {
			return nil, fmt.Errorf("写检查点: %w", err)
		}
	case err != nil:
		return nil, fmt.Errorf("查找已有检查点: %w", err)
	default:
		// 带上分区键 task_id，只访问一个分区（ADR-539）
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_checkpoint SET messages = $2::jsonb, blackboard = $3::jsonb, created_at = $4
WHERE id = $1 AND task_id = $5`, id, string(msg), bbArg, at, in.TaskID); err != nil {
			return nil, fmt.Errorf("更新检查点: %w", err)
		}
	}
	// 环形覆盖：只保留最近 3 个检查点
	if _, err := tx.Exec(ctx, `DELETE FROM platform.agent_checkpoint WHERE task_id = $1 AND id NOT IN (
  SELECT id FROM platform.agent_checkpoint WHERE task_id = $1 ORDER BY turn_seq DESC, created_at DESC, id DESC LIMIT 3
)`, in.TaskID); err != nil {
		return nil, fmt.Errorf("裁剪旧检查点: %w", err)
	}
	if err := s.touchTaskTx(ctx, tx, in.TaskID, at); err != nil {
		return nil, err
	}
	return &Checkpoint{ID: id, TaskID: in.TaskID, TurnSeq: in.TurnSeq, Messages: rawJSON(msg), Blackboard: bbRaw, CreatedAt: at}, nil
}

// SaveCheckpoint 保存检查点（第 20.3.4 节）：回合完成且结果落库之后才写，只保留最近 3 个。
func (s *Service) SaveCheckpoint(ctx context.Context, in SaveCheckpointInput) (*Checkpoint, error) {
	var out *Checkpoint
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.saveCheckpointTx(ctx, tx, in, s.d.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) latestCheckpointTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) (*Checkpoint, error) {
	cp, err := scanCheckpoint(tx.QueryRow(ctx, `SELECT `+checkpointCols+` FROM platform.agent_checkpoint
WHERE task_id = $1 ORDER BY turn_seq DESC, created_at DESC, id DESC LIMIT 1`, taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取最新检查点: %w", err)
	}
	return cp, nil
}

// LatestCheckpoint 返回最新检查点（按 turn_seq 倒序）；没有检查点时返回 (nil, nil)。
func (s *Service) LatestCheckpoint(ctx context.Context, taskID uuid.UUID) (*Checkpoint, error) {
	var out *Checkpoint
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.latestCheckpointTx(ctx, tx, taskID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListCheckpoints 按 turn_seq 升序返回保留的检查点（最多 3 个）。
func (s *Service) ListCheckpoints(ctx context.Context, taskID uuid.UUID) ([]Checkpoint, error) {
	out := []Checkpoint{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+checkpointCols+` FROM platform.agent_checkpoint WHERE task_id = $1
ORDER BY turn_seq ASC, created_at ASC, id ASC`, taskID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cp, err := scanCheckpoint(rows)
			if err != nil {
				return err
			}
			out = append(out, *cp)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取检查点列表: %w", err)
	}
	return out, nil
}
