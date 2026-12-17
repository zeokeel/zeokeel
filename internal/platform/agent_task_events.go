package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 事件与事件序号 ----

// encodeEventPayload 把负载规整为合法 JSON 文本。
func encodeEventPayload(payload any) (string, error) {
	var raw []byte
	switch p := payload.(type) {
	case nil:
		raw = []byte("{}")
	case json.RawMessage:
		raw = p
	case []byte:
		raw = p
	default:
		b, err := json.Marshal(p)
		if err != nil {
			return "", validationf("payload", reasonInvalid, "事件负载无法编码为 JSON: %v", err)
		}
		raw = b
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	if !json.Valid(raw) {
		return "", validationf("payload", reasonInvalid, "事件负载必须是合法 JSON")
	}
	if len(raw) > maxTaskEventPayload {
		return "", validationf("payload", reasonInvalid, "事件负载不得超过 64KB")
	}
	return string(raw), nil
}

// appendTaskEventTx 在同一事务内递增 agent_task.event_seq（UPDATE ... RETURNING，不靠 MAX+1）并写 agent_task_event。
func (s *Service) appendTaskEventTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, typ string, payload any, at time.Time) (int64, error) {
	typ = strings.TrimSpace(typ)
	if typ == "" {
		return 0, validationf("type", reasonRequired, "事件类型不能为空")
	}
	if utf8.RuneCountInString(typ) > maxTaskEventTypeLen {
		return 0, validationf("type", reasonInvalid, "事件类型不得超过 %d 个字符", maxTaskEventTypeLen)
	}
	raw, err := encodeEventPayload(payload)
	if err != nil {
		return 0, err
	}
	var seq int64
	err = tx.QueryRow(ctx, `UPDATE platform.agent_task SET event_seq = event_seq + 1, updated_at = GREATEST(updated_at, $2)
WHERE id = $1 RETURNING event_seq`, taskID, at).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, notFound("任务")
	}
	if err != nil {
		return 0, fmt.Errorf("分配事件序号: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_task_event (task_id, seq, at, type, payload) VALUES ($1, $2, $3, $4, $5::jsonb)`,
		taskID, seq, at, typ, raw); err != nil {
		return 0, fmt.Errorf("写任务事件: %w", err)
	}
	// 唤醒 SSE 订阅者（随事务提交送达；回滚则不送达，ADR-201）。
	if err := store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAgentTaskEvent, Key: taskID.String()}); err != nil {
		return 0, err
	}
	return seq, nil
}

// AppendTaskEventTx 在调用方事务内追加事件（与其它写入原子提交）。返回分配的事件序号。
func (s *Service) AppendTaskEventTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, typ string, payload any) (int64, error) {
	return s.appendTaskEventTx(ctx, tx, taskID, typ, payload, s.d.Now())
}

// AppendTaskEvent 在独立平台事务中追加事件，返回分配的事件序号。
func (s *Service) AppendTaskEvent(ctx context.Context, taskID uuid.UUID, typ string, payload any) (int64, error) {
	var seq int64
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		seq, err = s.appendTaskEventTx(ctx, tx, taskID, typ, payload, s.d.Now())
		return err
	})
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// ListTaskEvents 按 seq 升序读取 seq > afterSeq 的事件（SSE 断线 since=<seq> 补齐，第 20.6.4 节）。
// limit 为 0 时默认 200，最大 1000。
func (s *Service) ListTaskEvents(ctx context.Context, taskID uuid.UUID, afterSeq int64, limit int) ([]TaskEvent, error) {
	if afterSeq < 0 {
		return nil, validationf("since", reasonInvalid, "since 不能为负")
	}
	if limit <= 0 {
		limit = defaultTaskEventPage
	}
	if limit > maxTaskEventPage {
		limit = maxTaskEventPage
	}
	out := []TaskEvent{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM platform.agent_task WHERE id = $1`, taskID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("任务")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT task_id, seq, at, type, payload FROM platform.agent_task_event
WHERE task_id = $1 AND seq > $2 ORDER BY seq ASC LIMIT $3`, taskID, afterSeq, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev TaskEvent
			var payload []byte
			if err := rows.Scan(&ev.TaskID, &ev.Seq, &ev.At, &ev.Type, &payload); err != nil {
				return err
			}
			ev.Payload = rawJSON(payload)
			out = append(out, ev)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, agentWrapErr(err, "读取任务事件")
	}
	return out, nil
}
