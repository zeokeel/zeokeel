package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---- 黑板（agent_blackboard：只增不改、版本化读取、条目 ≤ 64KB、单任务 ≤ 1MB） ----

const blackboardCols = `id, user_id, task_id, key, kind, value, version, created_by_task_id, created_at, superseded_by`

func scanBlackboard(row pgx.Row) (*BlackboardEntry, error) {
	var e BlackboardEntry
	var value []byte
	if err := row.Scan(&e.ID, &e.UserID, &e.TaskID, &e.Key, &e.Kind, &value, &e.Version, &e.CreatedByTaskID, &e.CreatedAt, &e.SupersededBy); err != nil {
		return nil, err
	}
	e.Value = rawJSON(value)
	return &e, nil
}

// AppendBlackboard 追加一条黑板条目（只增不改）：同一 (task, key) 版本号 +1，旧版本 superseded_by 指向新条目。
// 单条目按 value::text 计 ≤ 64KB，任务全部条目合计 ≤ 1MB；超限返回 validation_failed 且不落库。
// 子任务写入上级/主任务黑板时可通过 CreatedByTaskID 记录写入方（须与黑板所有者同一用户）。
func (s *Service) AppendBlackboard(ctx context.Context, in BlackboardAppendInput) (*BlackboardEntry, error) {
	in.Key = strings.TrimSpace(in.Key)
	in.Kind = strings.TrimSpace(in.Kind)
	if in.TaskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if in.Key == "" {
		return nil, validationf("key", reasonRequired, "key 不能为空")
	}
	if utf8.RuneCountInString(in.Key) > maxBlackboardKeyLen {
		return nil, validationf("key", reasonInvalid, "key 不得超过 %d 个字符", maxBlackboardKeyLen)
	}
	if in.Kind == "" {
		return nil, validationf("kind", reasonRequired, "kind 不能为空")
	}
	if utf8.RuneCountInString(in.Kind) > maxBlackboardKindLen {
		return nil, validationf("kind", reasonInvalid, "kind 不得超过 %d 个字符", maxBlackboardKindLen)
	}
	val := bytes.TrimSpace(in.Value)
	if len(val) == 0 {
		return nil, validationf("value", reasonRequired, "value 必填")
	}
	if !json.Valid(val) {
		return nil, validationf("value", reasonInvalid, "value 必须是合法 JSON")
	}
	if in.CreatedByTaskID != nil && *in.CreatedByTaskID == uuid.Nil {
		return nil, validationf("createdByTaskId", reasonInvalid, "createdByTaskId 无效")
	}

	var out *BlackboardEntry
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.appendBlackboardTx(ctx, tx, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// appendBlackboardTx 在调用方事务内追加黑板条目（入参已校验）。
func (s *Service) appendBlackboardTx(ctx context.Context, tx pgx.Tx, in BlackboardAppendInput) (*BlackboardEntry, error) {
	val := bytes.TrimSpace(in.Value)
	var out *BlackboardEntry
	err := func() error {
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM platform.agent_task WHERE id = $1 FOR UPDATE`, in.TaskID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("任务")
		}
		if err != nil {
			return fmt.Errorf("锁定任务: %w", err)
		}
		creator := in.TaskID
		if in.CreatedByTaskID != nil {
			creator = *in.CreatedByTaskID
			if creator != in.TaskID {
				var cUser uuid.UUID
				err := tx.QueryRow(ctx, `SELECT user_id FROM platform.agent_task WHERE id = $1`, creator).Scan(&cUser)
				if errors.Is(err, pgx.ErrNoRows) {
					return validationf("createdByTaskId", reasonNotFound, "创建者任务不存在")
				}
				if err != nil {
					return fmt.Errorf("读取创建者任务: %w", err)
				}
				if cUser != owner {
					return validationf("createdByTaskId", reasonInvalid, "创建者任务与黑板所有者不属于同一用户")
				}
			}
		}
		// 大小校验：用数据库的 jsonb 规范化文本长度，与 ck_blackboard_entry_size 的 octet_length(value::text) 一致。
		var entryBytes, totalBytes int64
		if err := tx.QueryRow(ctx, `SELECT octet_length($2::jsonb::text),
  COALESCE((SELECT SUM(octet_length(value::text)) FROM platform.agent_blackboard WHERE task_id = $1), 0)`,
			in.TaskID, string(val)).Scan(&entryBytes, &totalBytes); err != nil {
			return fmt.Errorf("计算黑板条目大小: %w", err)
		}
		if entryBytes > blackboardMaxEntry {
			return validationf("value", reasonInvalid, "黑板单条目不得超过 64KB（当前 %d 字节）", entryBytes)
		}
		if totalBytes+entryBytes > blackboardMaxTask {
			return validationf("value", reasonInvalid, "黑板单任务总量不得超过 1MB（写入后将达 %d 字节）", totalBytes+entryBytes)
		}
		var version int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM platform.agent_blackboard WHERE task_id = $1 AND key = $2`,
			in.TaskID, in.Key).Scan(&version); err != nil {
			return fmt.Errorf("分配黑板版本: %w", err)
		}
		now := s.d.Now()
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard
(id, user_id, task_id, key, kind, value, version, created_by_task_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)`,
			id, owner, in.TaskID, in.Key, in.Kind, string(val), version, creator, now); err != nil {
			return fmt.Errorf("写黑板条目: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_blackboard SET superseded_by = $4
WHERE task_id = $1 AND key = $2 AND version < $3 AND superseded_by IS NULL`, in.TaskID, in.Key, version, id); err != nil {
			return fmt.Errorf("标记旧版本: %w", err)
		}
		if err := s.touchTaskTx(ctx, tx, in.TaskID, now); err != nil {
			return err
		}
		out = &BlackboardEntry{ID: id, UserID: owner, TaskID: in.TaskID, Key: in.Key, Kind: in.Kind,
			Value: rawJSON(val), Version: version, CreatedByTaskID: &creator, CreatedAt: now}
		return nil
	}()
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReadBlackboard 版本化读取：version=0 取最新版本；version>0 取指定版本；不存在返回 not_found。
func (s *Service) ReadBlackboard(ctx context.Context, taskID uuid.UUID, key string, version int) (*BlackboardEntry, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, validationf("key", reasonRequired, "key 不能为空")
	}
	if version < 0 {
		return nil, validationf("version", reasonInvalid, "version 不能为负")
	}
	var out *BlackboardEntry
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var row pgx.Row
		if version == 0 {
			row = tx.QueryRow(ctx, `SELECT `+blackboardCols+` FROM platform.agent_blackboard
WHERE task_id = $1 AND key = $2 ORDER BY version DESC LIMIT 1`, taskID, key)
		} else {
			row = tx.QueryRow(ctx, `SELECT `+blackboardCols+` FROM platform.agent_blackboard
WHERE task_id = $1 AND key = $2 AND version = $3`, taskID, key, version)
		}
		e, err := scanBlackboard(row)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("黑板条目")
		}
		if err != nil {
			return fmt.Errorf("读取黑板条目: %w", err)
		}
		out = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListBlackboard 返回黑板的最新投影：每个 key 只返回最新版本，按 key 升序（只读投影，第 20.3.10 节）。
func (s *Service) ListBlackboard(ctx context.Context, taskID uuid.UUID) ([]BlackboardEntry, error) {
	out := []BlackboardEntry{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		proj, err := s.blackboardProjectionTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		out = proj
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// BlackboardHistory 返回某 key 的全部历史版本（按 version 升序，只增不改）。
func (s *Service) BlackboardHistory(ctx context.Context, taskID uuid.UUID, key string) ([]BlackboardEntry, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, validationf("key", reasonRequired, "key 不能为空")
	}
	out := []BlackboardEntry{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+blackboardCols+` FROM platform.agent_blackboard
WHERE task_id = $1 AND key = $2 ORDER BY version ASC`, taskID, key)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanBlackboard(rows)
			if err != nil {
				return err
			}
			out = append(out, *e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取黑板历史: %w", err)
	}
	return out, nil
}
