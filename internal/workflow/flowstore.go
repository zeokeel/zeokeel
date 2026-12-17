package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// instanceRow 是 flow_instance 的一行。
type instanceRow struct {
	ID         uuid.UUID
	WorkflowID string
	DSLVersion int64
	Status     string
	Input      json.RawMessage
	Context    json.RawMessage
	State      json.RawMessage // 执行器内部状态（第 11.4.1 节）
	Position   string
	WaitingFor map[string]any
	RunAs      uuid.UUID
	TriggerKey *string
	StartedAt  time.Time
	UpdatedAt  time.Time
	Error      json.RawMessage
}

func scanInstance(row pgx.Row) (*instanceRow, error) {
	var r instanceRow
	var waiting []byte
	if err := row.Scan(&r.ID, &r.WorkflowID, &r.DSLVersion, &r.Status, &r.Input, &r.Context, &r.Position, &waiting, &r.RunAs,
		&r.TriggerKey, &r.StartedAt, &r.UpdatedAt, &r.Error, &r.State); err != nil {
		return nil, err
	}
	if len(waiting) > 0 {
		_ = json.Unmarshal(waiting, &r.WaitingFor)
	}
	return &r, nil
}

// insertInstance 以 INSERT … ON CONFLICT DO NOTHING 创建实例（trigger_key 或 id 去重）；
// 已存在时返回已有实例的 ID（inserted = false）。
func insertInstance(ctx context.Context, tx pgx.Tx, n store.AppNames, r *instanceRow) (id uuid.UUID, inserted bool, err error) {
	tag, err := tx.Exec(ctx, sqlq("instance_insert", n),
		r.ID, r.WorkflowID, r.DSLVersion, r.Status, []byte(r.Input), []byte(r.Context), r.Position, r.RunAs, r.TriggerKey, r.StartedAt, []byte(r.State))
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("创建流程实例: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return r.ID, true, nil
	}
	if r.TriggerKey != nil {
		err = tx.QueryRow(ctx, sqlq("instance_by_trigger", n), *r.TriggerKey).Scan(&id)
		return id, false, err
	}
	return r.ID, false, nil
}

func lockInstance(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID) (*instanceRow, error) {
	r, err := scanInstance(tx.QueryRow(ctx, sqlq("instance_lock", n), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func getInstance(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID) (*instanceRow, error) {
	r, err := scanInstance(tx.QueryRow(ctx, sqlq("instance_get", n), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// nextSeq 返回实例的下一个 flow_step 序号。
func nextSeq(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID) (int, error) {
	var s int
	err := tx.QueryRow(ctx, sqlq("step_next_seq", n), id).Scan(&s)
	return s, err
}

func jsonOrNil(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// saveRun 保存一次推进的结果：实例状态与步骤。
func saveRun(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID, m *machine, out runOutcome, now time.Time) error {
	for _, s := range m.steps {
		var e any
		if s.Error != nil {
			e = jsonOrNil(s.Error)
		}
		if _, err := tx.Exec(ctx, sqlq("step_insert", n), id, s.Seq, s.Position, s.TaskType, s.Status, jsonOrNil(s.Input), jsonOrNil(s.Output), e,
			s.StartedAt, s.FinishedAt); err != nil {
			return fmt.Errorf("写入 flow_step: %w", err)
		}
	}
	m.steps = nil
	ctxJSON, err := m.contextJSON()
	if err != nil {
		return err
	}
	stJSON, err := m.stateJSON()
	if err != nil {
		return err
	}
	status := out.Status
	var waiting, errJSON any
	if status == FlowWaiting || out.HTTP != nil {
		waiting = jsonOrNil(out.WaitingFor)
	}
	if out.Error != nil {
		errJSON = jsonOrNil(out.Error)
	}
	_, err = tx.Exec(ctx, sqlq("instance_save", n), id, status, ctxJSON, m.position, waiting, errJSON, now, stJSON)
	return err
}
