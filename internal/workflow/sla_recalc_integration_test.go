package workflow

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

// mutableCals 是可替换的日历源，并记录 Refresh 次数（重算前刷新本实例的日历缓存）。
type mutableCals struct {
	mu        sync.Mutex
	m         map[string]*worktime.Calendar
	refreshed int
}

func (c *mutableCals) Calendar(_ context.Context, name string) (*worktime.Calendar, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slaCals(c.m).Calendar(context.Background(), name)
}

func (c *mutableCals) Refresh(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshed++
	return nil
}

func (c *mutableCals) set(name string, cal *worktime.Calendar) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cal.Name = name
	c.m[name] = cal
}

// 修改日历后批量重算进行中的服务时限（第 11.12 节第 5 条）：运行中的计时按新日历重算截止与预警时刻并写回；
// 新截止时刻已过的立即超时（发 sla.breached 与通知）；暂停中的与使用其他日历的不受影响。
func TestSLARecalcOnCalendarChange(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t, slaTicketObject)
	w := &fakeSLAWriter{}
	clk := &slaClockNow{}
	clk.set("2026-12-14 10:00")
	cals := &mutableCals{m: map[string]*worktime.Calendar{}}
	cals.set("support", slaCal())
	eng := expr.NewEngine(expr.EngineOptions{Calendars: cals})
	te.deps.Expr = eng
	te.deps.Defs = NewCatalog(te.env.Runtime, eng, te.env.APIGroup)
	te.deps.SLAFields = w
	te.deps.Now = clk.Now
	te.rebuild(t)
	ctx := context.Background()

	running, paused, assignee := uuid.New(), uuid.New(), uuid.New()
	te.recordEvent(t, "created", map[string]any{"id": running.String(), "row_version": 1, "title": "打印机坏了", "priority": "p1",
		"status": "new", "assignee": assignee.String()}, nil)
	te.recordEvent(t, "created", map[string]any{"id": paused.String(), "row_version": 1, "title": "等客户", "priority": "p1", "status": "waiting"}, nil)
	te.runJobs(t, 5)
	if c := te.clock(t, running); c == nil || !c.DueAt.Equal(slaAt("2026-12-14 14:00")) {
		t.Fatalf("开始计时：%+v", c)
	}

	// 其他日历变化：不影响
	if n, err := te.e.RecalcSLA(ctx, "other"); err != nil || n != 0 {
		t.Fatalf("其他日历 = %d, %v", n, err)
	}

	// 营业时间改为 09:00–12:00：10:00 起 4 小时 → 当天 2 小时 + 次日 2 小时 = 12-15 11:00
	clk.set("2026-12-14 10:30")
	short := worktime.Default(slaLoc)
	short.Hours = []worktime.Span{{Start: 9 * 60, End: 12 * 60}}
	cals.set("support", short)
	n, err := te.e.RecalcSLA(ctx, "support")
	if err != nil || n != 1 {
		t.Fatalf("重算 = %d, %v", n, err)
	}
	if cals.refreshed == 0 {
		t.Error("重算前应刷新日历缓存")
	}
	c := te.clock(t, running)
	if c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-15 11:00")) || !c.WarnAt.Equal(slaAt("2026-12-15 10:00")) {
		t.Fatalf("按新日历重算：%+v", c)
	}
	wr := w.last(t)
	if wr.ID != running || wr.Values["resolve_due"] != slaAt("2026-12-15 11:00").UTC().Format(time.RFC3339) {
		t.Fatalf("写回新截止时间：%+v", wr)
	}
	if pc := te.clock(t, paused); pc.Status != slaPaused || pc.DueAt != nil {
		t.Fatalf("暂停中的不受影响：%+v", pc)
	}

	// 改为 7×24 且已过 14:00：10:00 + 4h = 14:00 ≤ 15:00 → 立即超时
	clk.set("2026-12-14 15:00")
	cals.set("support", worktime.Always(slaLoc))
	if n, err = te.e.RecalcSLA(ctx, "support"); err != nil || n != 1 {
		t.Fatalf("重算 = %d, %v", n, err)
	}
	if c = te.clock(t, running); c.Status != slaBreached || te.outboxTypes(t, "breached") != 1 {
		t.Fatalf("新截止已过应超时：%+v", c)
	}
	if w.last(t).Values["resolve_sla"] != "breached" || len(te.slaNotifications(t)) != 1 {
		t.Fatalf("超时写回与通知：%+v", w.last(t))
	}
	// 已超时的不再重算
	if n, err = te.e.RecalcSLA(ctx, "support"); err != nil || n != 0 {
		t.Fatalf("再次重算 = %d, %v", n, err)
	}
}

// 日历变更在平台事务中入队 sla.recalc（平台任务，按日历名去重），由 worker 执行 RecalcSLA。
func TestEnqueueSLARecalc(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t, slaTicketObject)
	for range 2 {
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error { return EnqueueSLARecalc(ctx, tx, "support") })
	}
	var n int
	var payload []byte
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), min(payload::text) FROM platform.job WHERE kind = $1 AND app_key IS NULL AND status = 'queued'`,
			KindSLARecalc).Scan(&n, &payload)
	})
	if n != 1 || string(payload) != `{"calendar": "support"}` {
		t.Fatalf("入队 %d 个，payload %s", n, payload)
	}
}
