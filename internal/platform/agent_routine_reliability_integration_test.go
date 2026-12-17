package platform

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 定时任务调度可靠性（ADR-322）。

func routineNextFire(t *testing.T, e *testEnv, id uuid.UUID) time.Time {
	t.Helper()
	var at time.Time
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT next_fire_at FROM platform.agent_routine WHERE id = $1`, id).Scan(&at)
	})
	return at
}

// TestRoutineTickIsolatesFailures（审计 6.3-6）：排在前面的定时任务触发失败（且记失败本身也失败）时，
// 排在后面的到期定时任务照常触发；失败的那条 next_fire_at 也要推后，不会每分钟卡住整轮。
func TestRoutineTickIsolatesFailures(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("rt_iso"))
	p := principal(u)
	bad := e.createRoutine(t, p, "坏的定时任务")
	good := e.createRoutine(t, p, "好的定时任务")
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '2 days', schedule = '"bad"'::jsonb WHERE id = $1`, bad)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.agent_routine WHERE id = $1`, bad) })
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 day' WHERE id = $1`, good)
	_, _ = e.svc.RoutineTick(ctx)
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND task_id IS NOT NULL`, good); c != 1 {
		t.Fatalf("排在坏定时任务后面的应照常触发，运行记录 %d", c)
	}
	if next := routineNextFire(t, e, bad); !next.After(time.Now()) {
		t.Fatalf("坏定时任务的下次运行时间应推后，得到 %s", next)
	}
}

// TestRoutineTodoTickVisitsAllRoutines（审计 6.3-7）："收到新待办"触发按游标最旧优先轮流处理，
// 不会因为每轮只处理前 N 条（按 ID）而让后面的定时任务永远轮不到。
func TestRoutineTodoTickVisitsAllRoutines(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	old := routineTickBatch
	routineTickBatch = 1
	defer func() { routineTickBatch = old }()
	u := e.seedUser(t, uniq("rt_todo_rr"))
	p := principal(u)
	a := uuid.MustParse(e.createEventRoutine(t, p, map[string]any{"kind": "todo"}, nil)["id"].(string))
	b := uuid.MustParse(e.createEventRoutine(t, p, map[string]any{"kind": "todo"}, nil)["id"].(string))
	e.exec(t, `UPDATE platform.agent_routine SET enabled = false WHERE trigger_kind = 'todo' AND user_id <> $1`, u)
	e.exec(t, `UPDATE platform.agent_routine SET event_cursor = now() - interval '1 hour' WHERE id IN ($1, $2)`, a, b)
	for range 2 {
		_, _ = e.svc.RoutineTick(ctx) // 其他用例留下的定时任务可能出错；这里只看两条是否都被轮到
	}
	for _, id := range []uuid.UUID{a, b} {
		if c := e.count(t, `SELECT count(*) FROM platform.agent_routine WHERE id = $1 AND event_cursor > now() - interval '10 minutes'`, id); c != 1 {
			t.Fatalf("定时任务 %s 没有被轮到", id)
		}
	}
}

// TestRoutineDateTriggerTransientErrorRetriesSameDay（审计 6.3-9 / 6.3-8）：日期触发检查时数据源暂时出错，
// 不把下次检查推到明天，而是几分钟后重试；恢复后当天照常触发。查询在事务之外进行。
func TestRoutineDateTriggerTransientErrorRetriesSameDay(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	rec := uuid.Must(uuid.NewV7())
	src := &fakeRoutineSource{due: []RoutineRecordRef{{ID: rec, Title: "C 合同"}}}
	e.svc.SetRoutineRecordSource(src)
	p := principal(e.seedUser(t, uniq("rt_date_retry")))
	out := e.createEventRoutine(t, p, map[string]any{
		"kind": "date", "app": "crm", "object": "contract", "field": "end_date", "fieldType": "date", "daysBefore": 3,
		"labels": map[string]any{"object": "合同", "field": "到期日"},
	}, map[string]any{"schedule": map[string]any{"kind": "daily", "time": "00:00"}, "timezone": "UTC"})
	id := uuid.MustParse(out["id"].(string))
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, id)
	src.err = errors.New("数据库连接中断")
	_, _ = e.svc.RoutineTick(ctx)
	next := routineNextFire(t, e, id)
	if d := time.Until(next); d <= 0 || d > routineDateRetry+time.Minute {
		t.Fatalf("暂时出错后应在 %s 内重试，下次检查 %s（还有 %s）", routineDateRetry, next, d)
	}
	src.err = nil
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 second' WHERE id = $1`, id)
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND task_id IS NOT NULL`, id); c != 1 {
		t.Fatalf("恢复后应当天触发，运行记录 %d", c)
	}
}
