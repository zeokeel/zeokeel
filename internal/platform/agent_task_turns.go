package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 回合（agent_turn_record） ----

const turnCols = `id, task_id, seq, state, request, response, tool_calls, usage, started_at, ended_at`

func scanTurn(row pgx.Row) (*TurnRecord, error) {
	var t TurnRecord
	var state string
	var request, response, toolCalls, usage []byte
	if err := row.Scan(&t.ID, &t.TaskID, &t.Seq, &state, &request, &response, &toolCalls, &usage, &t.StartedAt, &t.EndedAt); err != nil {
		return nil, err
	}
	t.State = TurnState(state)
	t.Request = rawJSON(request)
	t.Response = rawJSON(response)
	t.Usage = rawJSON(usage)
	if len(toolCalls) > 0 {
		if err := json.Unmarshal(toolCalls, &t.ToolCalls); err != nil {
			return nil, fmt.Errorf("解析回合 tool_calls: %w", err)
		}
	}
	return &t, nil
}

func (s *Service) listTurnsTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) ([]TurnRecord, error) {
	rows, err := tx.Query(ctx, `SELECT `+turnCols+` FROM platform.agent_turn_record WHERE task_id = $1 ORDER BY seq ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("读取回合列表: %w", err)
	}
	defer rows.Close()
	out := []TurnRecord{}
	for rows.Next() {
		t, err := scanTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Service) latestTurnTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, lock bool) (*TurnRecord, error) {
	q := `SELECT ` + turnCols + ` FROM platform.agent_turn_record WHERE task_id = $1 ORDER BY seq DESC LIMIT 1`
	if lock {
		q += ` FOR UPDATE`
	}
	t, err := scanTurn(tx.QueryRow(ctx, q, taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取最新回合: %w", err)
	}
	return t, nil
}

func (s *Service) getTurnTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, seq int, lock bool) (*TurnRecord, error) {
	q := `SELECT ` + turnCols + ` FROM platform.agent_turn_record WHERE task_id = $1 AND seq = $2`
	if lock {
		q += ` FOR UPDATE`
	}
	t, err := scanTurn(tx.QueryRow(ctx, q, taskID, seq))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("回合")
	}
	if err != nil {
		return nil, fmt.Errorf("读取回合: %w", err)
	}
	return t, nil
}

// LatestTurn 返回最新回合；没有回合时返回 (nil, nil)。
func (s *Service) LatestTurn(ctx context.Context, taskID uuid.UUID) (*TurnRecord, error) {
	var out *TurnRecord
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.latestTurnTx(ctx, tx, taskID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListTurns 按 seq 升序返回任务的全部回合。
func (s *Service) ListTurns(ctx context.Context, taskID uuid.UUID) ([]TurnRecord, error) {
	var out []TurnRecord
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.listTurnsTx(ctx, tx, taskID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func validateToolCalls(calls []TurnToolCall) error {
	for i, c := range calls {
		if utf8.RuneCountInString(c.ID) > 200 {
			return validationf("toolCalls", reasonInvalid, "toolCalls[%d].id 过长", i)
		}
		if utf8.RuneCountInString(c.CapabilityID) > maxTaskCapLen {
			return validationf("toolCalls", reasonInvalid, "toolCalls[%d].capabilityId 过长", i)
		}
		if len(bytes.TrimSpace(c.Result)) > 0 && !json.Valid(c.Result) {
			return validationf("toolCalls", reasonInvalid, "toolCalls[%d].result 必须是合法 JSON", i)
		}
	}
	return nil
}

func encodeToolCalls(calls []TurnToolCall) (any, error) {
	if calls == nil {
		return nil, nil
	}
	if err := validateToolCalls(calls); err != nil {
		return nil, err
	}
	b, err := json.Marshal(calls)
	if err != nil {
		return nil, fmt.Errorf("编码 tool_calls: %w", err)
	}
	return string(b), nil
}

// BeginTurn 在任务内事务分配回合序号（MAX(seq)+1，任务行锁内）并先记录为 streaming（先记录再执行）。
// 仅 running 任务可开始新回合；同一任务允许多个未完成回合（调度器应保证串行）便于崩溃/重试场景分析。
func (s *Service) BeginTurn(ctx context.Context, in BeginTurnInput) (*TurnRecord, error) {
	if in.TaskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	trimmed := bytes.TrimSpace(in.Request)
	if len(trimmed) == 0 {
		return nil, validationf("request", reasonRequired, "request 必填")
	}
	if !json.Valid(trimmed) || bytes.Equal(trimmed, []byte("null")) {
		return nil, validationf("request", reasonInvalid, "request 必须是合法 JSON")
	}
	var out *TurnRecord
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT state FROM platform.agent_task WHERE id = $1 FOR UPDATE`, in.TaskID).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("任务")
		}
		if err != nil {
			return fmt.Errorf("锁定任务: %w", err)
		}
		if TaskState(state) != TaskRunning {
			return contract.Errorf(contract.CodeConflict, "仅 running 任务可开始新回合（当前 %s）", state)
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.agent_turn_record WHERE task_id = $1 AND state IN ('pending','streaming'))`, in.TaskID).Scan(&active); err != nil {
			return fmt.Errorf("检查未完成回合: %w", err)
		}
		if active {
			return contract.Errorf(contract.CodeConflict, "任务已有进行中的回合，不能同时开始新回合")
		}
		var seq int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM platform.agent_turn_record WHERE task_id = $1`, in.TaskID).Scan(&seq); err != nil {
			return fmt.Errorf("分配回合序号: %w", err)
		}
		now := s.d.Now()
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, started_at)
VALUES ($1, $2, $3, 'streaming', $4::jsonb, $5)`, id, in.TaskID, seq, string(trimmed), now); err != nil {
			return fmt.Errorf("写回合记录: %w", err)
		}
		if err := s.touchTaskTx(ctx, tx, in.TaskID, now); err != nil {
			return err
		}
		out = &TurnRecord{ID: id, TaskID: in.TaskID, Seq: seq, State: TurnStreaming, Request: rawJSON(trimmed), StartedAt: now}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RecordTurnToolCalls 更新执行中回合（pending / streaming）已发起的工具调用及其结果（第 20.3.8 节异步工具：
// 投递时写 SideEffect 标记且 Result 为空；轮询到结果后填入 Result）。已完成/失败的回合不可修改。
func (s *Service) RecordTurnToolCalls(ctx context.Context, taskID uuid.UUID, seq int, calls []TurnToolCall) (*TurnRecord, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if calls == nil {
		calls = []TurnToolCall{}
	}
	callsArg, err := encodeToolCalls(calls)
	if err != nil {
		return nil, err
	}
	var out *TurnRecord
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.lockTaskRowTx(ctx, tx, taskID); err != nil {
			return err
		}
		if err := s.ensureTaskNotTerminalTx(ctx, tx, taskID); err != nil {
			return err
		}
		turn, err := s.getTurnTx(ctx, tx, taskID, seq, true)
		if err != nil {
			return err
		}
		if turn.State != TurnPending && turn.State != TurnStreaming {
			return contract.Errorf(contract.CodeConflict, "回合 %d 当前为 %s，不能修改工具调用", seq, turn.State)
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET tool_calls = $3::jsonb WHERE task_id = $1 AND seq = $2`,
			taskID, seq, callsArg); err != nil {
			return fmt.Errorf("更新回合工具调用: %w", err)
		}
		if err := s.touchTaskTx(ctx, tx, taskID, now); err != nil {
			return err
		}
		turn.ToolCalls = calls
		out = turn
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// lockTaskRowTx 锁定任务行（SELECT ... FOR UPDATE）；不存在返回 not_found。
func (s *Service) lockTaskRowTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM platform.agent_task WHERE id = $1 FOR UPDATE`, taskID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("任务")
	}
	if err != nil {
		return fmt.Errorf("锁定任务: %w", err)
	}
	return nil
}

// ensureTaskNotTerminalTx 拒绝在终态任务上继续写回合/检查点（取消或结束后不得再改执行记录）。
// 必须在已锁定任务行的事务内调用。
func (s *Service) ensureTaskNotTerminalTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) error {
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM platform.agent_task WHERE id = $1`, taskID).Scan(&state); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("任务")
		}
		return fmt.Errorf("读取任务状态: %w", err)
	}
	if TaskState(state).IsTerminal() {
		return contract.Errorf(contract.CodeConflict, "任务已处于终态（%s），不能继续修改执行记录", state)
	}
	return nil
}

// CompleteTurn 把回合置为 done（response / tool_calls / usage / ended_at）。
// ToolCalls 为 nil 时保留已用 RecordTurnToolCalls 记录的工具调用；非 nil（含空切片）时整体替换。
// CheckpointMessages 非空时在同一事务内保存检查点（turn_seq = Seq）；失败则整事务回滚（回合保持原状态）。
// RecordTurnResponse 在回合仍 pending/streaming 时写入模型响应（等待确认/审批的回合必须持久化 assistant blocks，
// 以便恢复时检查点能包含 assistant tool_use 并与 tool_result 成对；审计 H4-2）。
func (s *Service) RecordTurnResponse(ctx context.Context, taskID uuid.UUID, seq int, response json.RawMessage) (*TurnRecord, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if seq < 1 {
		return nil, validationf("seq", reasonInvalid, "seq 必须 ≥ 1")
	}
	if len(bytes.TrimSpace(response)) == 0 || !json.Valid(response) {
		return nil, validationf("response", reasonInvalid, "response 必须是合法 JSON")
	}
	var out *TurnRecord
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.lockTaskRowTx(ctx, tx, taskID); err != nil {
			return err
		}
		if err := s.ensureTaskNotTerminalTx(ctx, tx, taskID); err != nil {
			return err
		}
		turn, err := s.getTurnTx(ctx, tx, taskID, seq, true)
		if err != nil {
			return err
		}
		if turn.State != TurnPending && turn.State != TurnStreaming {
			return contract.Errorf(contract.CodeConflict, "回合 %d 当前为 %s，不能写入响应", seq, turn.State)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET response = $3::jsonb WHERE task_id = $1 AND seq = $2`,
			taskID, seq, string(response)); err != nil {
			return fmt.Errorf("写入回合响应: %w", err)
		}
		out, err = s.getTurnTx(ctx, tx, taskID, seq, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) CompleteTurn(ctx context.Context, in CompleteTurnInput) (*TurnRecord, error) {
	return s.finishTurn(ctx, in.TaskID, in.Seq, TurnDone, in.Response, in.ToolCalls, in.Usage, true, in.CheckpointMessages, in.CheckpointBlackboard)
}

// FailTurn 把回合置为 failed（模型调用失败等；不写检查点）。ToolCalls 语义同 CompleteTurn（nil 保留已有记录）。
func (s *Service) FailTurn(ctx context.Context, in FailTurnInput) (*TurnRecord, error) {
	return s.finishTurn(ctx, in.TaskID, in.Seq, TurnFailed, in.Response, in.ToolCalls, in.Usage, false, nil, nil)
}

func (s *Service) finishTurn(ctx context.Context, taskID uuid.UUID, seq int, to TurnState, response json.RawMessage,
	calls []TurnToolCall, usage json.RawMessage, allowCheckpoint bool, cpMessages, cpBlackboard json.RawMessage) (*TurnRecord, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if len(bytes.TrimSpace(response)) > 0 && !json.Valid(response) {
		return nil, validationf("response", reasonInvalid, "response 必须是合法 JSON")
	}
	if len(bytes.TrimSpace(usage)) > 0 && !json.Valid(usage) {
		return nil, validationf("usage", reasonInvalid, "usage 必须是合法 JSON")
	}
	callsArg, err := encodeToolCalls(calls)
	if err != nil {
		return nil, err
	}
	var out *TurnRecord
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.lockTaskRowTx(ctx, tx, taskID); err != nil {
			return err
		}
		if err := s.ensureTaskNotTerminalTx(ctx, tx, taskID); err != nil {
			return err
		}
		turn, err := s.getTurnTx(ctx, tx, taskID, seq, true)
		if err != nil {
			return err
		}
		if turn.State != TurnPending && turn.State != TurnStreaming {
			return contract.Errorf(contract.CodeConflict, "回合 %d 当前为 %s，不能标记为 %s", seq, turn.State, to)
		}
		now := s.d.Now()
		// ToolCalls 为 nil 时保留已通过 RecordTurnToolCalls 记录的工具调用（避免完成回合时丢掉副作用记录）；
		// 显式传入（含空切片）时整体替换。见 CompleteTurn / FailTurn 注释。
		// response 为 NULL 时保留已持久化的模型响应（等待/取消/失败后的恢复需要 assistant tool_use；见 RecordTurnResponse）。
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET state = $3, response = COALESCE($4::jsonb, response),
 tool_calls = COALESCE($5::jsonb, tool_calls), usage = $6::jsonb, ended_at = $7 WHERE task_id = $1 AND seq = $2`,
			taskID, seq, string(to), jsonArg(response), callsArg, jsonArg(usage), now); err != nil {
			return fmt.Errorf("更新回合: %w", err)
		}
		if err := s.touchTaskTx(ctx, tx, taskID, now); err != nil {
			return err
		}
		if allowCheckpoint && len(bytes.TrimSpace(cpMessages)) > 0 {
			if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{
				TaskID: taskID, TurnSeq: seq, Messages: cpMessages, Blackboard: cpBlackboard,
			}, now); err != nil {
				return err
			}
		}
		updated, err := s.getTurnTx(ctx, tx, taskID, seq, false)
		if err != nil {
			return err
		}
		out = updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
