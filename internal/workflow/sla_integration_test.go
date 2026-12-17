package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

type slaCals map[string]*worktime.Calendar

func (c slaCals) Calendar(_ context.Context, name string) (*worktime.Calendar, error) {
	if cal, ok := c[name]; ok {
		return cal, nil
	}
	return nil, errors.New("日历不存在")
}

type fakeSLAWriter struct {
	mu     sync.Mutex
	writes []slaWritten
}

type slaWritten struct {
	App, Object string
	Env         contract.Env
	ID          uuid.UUID
	Values      map[string]any
}

func (f *fakeSLAWriter) SetSLAFields(_ context.Context, app string, env contract.Env, object string, id uuid.UUID, values map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, slaWritten{app, object, env, id, values})
	return nil
}

func (f *fakeSLAWriter) last(t *testing.T) slaWritten {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		t.Fatal("没有写回")
	}
	return f.writes[len(f.writes)-1]
}

const slaTicketObject = `{"apiVersion":"paas.example.com/v1","kind":"Object","metadata":{"name":"ticket","id":"obj_ticket","title":"工单"},"spec":{
"titleField":"title",
"schema":{"type":"object","properties":{
 "title":{"type":"string"},
 "priority":{"type":"string","enum":["p1","p2"]},
 "status":{"type":"string","enum":["new","waiting","resolved"]},
 "assignee":{"type":"string","format":"uuid","x-zeokeel-type":"user"},
 "resolve_due":{"type":"string","format":"date-time","readOnly":true},
 "resolve_sla":{"type":"string","enum":["running","paused","met","breached"],"readOnly":true}}},
"sla":[{"name":"resolve","title":"解决时限","calendar":"support",
 "pause":"self.status == 'waiting'","stop":"self.status == 'resolved'",
 "target":"self.priority == 'p1' ? duration('4h') : duration('16h')","warnBefore":"1h",
 "fields":{"due":"resolve_due","state":"resolve_sla"},
 "onWarn":{"notify":{"toField":"assignee"}},
 "onBreach":{"notify":{"toField":"assignee","toRole":"supervisor"}}}]}}`

type slaClockNow struct {
	mu sync.Mutex
	t  time.Time
}

func (c *slaClockNow) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *slaClockNow) set(s string)   { c.mu.Lock(); defer c.mu.Unlock(); c.t = slaAt(s) }

func newSLAEnv(t *testing.T) (*testEnv, *fakeSLAWriter, *slaClockNow) {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t, slaTicketObject)
	w := &fakeSLAWriter{}
	clk := &slaClockNow{}
	clk.set("2026-12-14 10:00")
	eng := expr.NewEngine(expr.EngineOptions{Calendars: slaCals{"support": slaCal()}})
	te.deps.Expr = eng
	te.deps.Defs = NewCatalog(te.env.Runtime, eng, te.env.APIGroup)
	te.deps.SLAFields = w
	te.deps.Now = clk.Now
	te.rebuild(t)
	return te, w, clk
}

func (te *testEnv) recordEvent(t *testing.T, typ string, rec map[string]any, changes map[string]any) {
	t.Helper()
	data := map[string]any{"actor": map[string]any{"id": uuid.Nil.String()}, "record": rec}
	if changes != nil {
		data["changes"] = changes
	}
	te.emit(t, EventTypePrefix(te.env.APIGroup)+".record."+typ, te.key+"/ticket", data)
}

func (te *testEnv) clock(t *testing.T, id uuid.UUID) *slaClock {
	t.Helper()
	var c *slaClock
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := loadClocks(ctx, tx, te.names, "obj_ticket", id)
		if err != nil {
			return err
		}
		c = rows["resolve"]
		return nil
	})
	return c
}

func (te *testEnv) outboxTypes(t *testing.T, suffix string) int {
	t.Helper()
	n := 0
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+te.names.SysSchema+`.outbox WHERE event->>'type' = $1`,
			EventTypePrefix(te.env.APIGroup)+".sla."+suffix).Scan(&n)
	})
	return n
}

func TestSLAEventDriven(t *testing.T) {
	te, w, clk := newSLAEnv(t)
	id, assignee := uuid.New(), uuid.New()
	rec := map[string]any{"id": id.String(), "row_version": 1, "title": "打印机坏了", "priority": "p1", "status": "new", "assignee": assignee.String()}
	te.recordEvent(t, "created", rec, nil)
	te.runJobs(t, 5)
	c := te.clock(t, id)
	if c == nil || c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-14 14:00")) || !c.WarnAt.Equal(slaAt("2026-12-14 13:00")) || c.Title != "打印机坏了" {
		t.Fatalf("开始计时：%+v", c)
	}
	wr := w.last(t)
	if wr.Object != "ticket" || wr.ID != id || wr.Values["resolve_sla"] != "running" || wr.Values["resolve_due"] != slaAt("2026-12-14 14:00").UTC().Format(time.RFC3339) {
		t.Fatalf("写回：%+v", wr)
	}

	// 只改写回字段的更新不触发计时任务
	before := len(te.jobs(t, KindSLAEval))
	rec["row_version"] = 2
	te.recordEvent(t, "updated", rec, map[string]any{"resolve_due": []any{nil, "x"}, "resolve_sla": []any{nil, "running"}})
	te.runJobs(t, 5)
	if n := len(te.jobs(t, KindSLAEval)); n != before {
		t.Fatalf("写回字段更新不应入队：%d → %d", before, n)
	}

	// 11:00 进入等待客户 → 暂停
	clk.set("2026-12-14 11:00")
	rec["row_version"], rec["status"] = 3, "waiting"
	te.recordEvent(t, "updated", rec, map[string]any{"status": []any{"new", "waiting"}})
	te.runJobs(t, 5)
	if c = te.clock(t, id); c.Status != slaPaused || c.ElapsedS != 3600 {
		t.Fatalf("暂停：%+v", c)
	}
	if wr = w.last(t); wr.Values["resolve_sla"] != "paused" || wr.Values["resolve_due"] != nil {
		t.Fatalf("暂停写回：%+v", wr)
	}

	// 更旧的事件被丢弃
	old := map[string]any{"id": id.String(), "row_version": 1, "title": "打印机坏了", "priority": "p1", "status": "new"}
	te.recordEvent(t, "updated", old, map[string]any{"priority": []any{"p2", "p1"}})
	te.runJobs(t, 5)
	if c = te.clock(t, id); c.Status != slaPaused {
		t.Fatalf("旧事件应被丢弃：%+v", c)
	}

	// 次日 10:00 恢复 → 13:00 到期
	clk.set("2026-12-15 10:00")
	rec["row_version"], rec["status"] = 4, "new"
	te.recordEvent(t, "updated", rec, map[string]any{"status": []any{"waiting", "new"}})
	te.runJobs(t, 5)
	if c = te.clock(t, id); c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-15 13:00")) {
		t.Fatalf("恢复：%+v", c)
	}

	// 12:00 解决 → 达成，发 sla.met
	clk.set("2026-12-15 12:00")
	rec["row_version"], rec["status"] = 5, "resolved"
	te.recordEvent(t, "transitioned", rec, nil)
	te.runJobs(t, 5)
	if c = te.clock(t, id); c.Status != slaMet {
		t.Fatalf("达成：%+v", c)
	}
	if te.outboxTypes(t, "met") != 1 || w.last(t).Values["resolve_sla"] != "met" {
		t.Fatalf("达成事件与写回：%d %+v", te.outboxTypes(t, "met"), w.last(t))
	}
}

func TestSLATickWarnAndBreach(t *testing.T) {
	te, w, clk := newSLAEnv(t)
	sup := uuid.New()
	te.dir.roles["supervisor"] = []uuid.UUID{sup}
	id, assignee := uuid.New(), uuid.New()
	te.recordEvent(t, "created", map[string]any{"id": id.String(), "row_version": 1, "title": "网络中断", "priority": "p1", "status": "new",
		"assignee": assignee.String()}, nil)
	te.runJobs(t, 5)
	ctx := context.Background()

	clk.set("2026-12-14 12:59")
	if err := te.e.RunSystemTask(ctx, SLATickTask); err != nil {
		t.Fatal(err)
	}
	if te.outboxTypes(t, "warning") != 0 {
		t.Fatal("未到预警时刻")
	}
	clk.set("2026-12-14 13:00")
	if err := te.e.RunSystemTask(ctx, SLATickTask); err != nil {
		t.Fatal(err)
	}
	if te.outboxTypes(t, "warning") != 1 || !te.clock(t, id).Warned {
		t.Fatalf("预警：%d", te.outboxTypes(t, "warning"))
	}
	notes := te.slaNotifications(t)
	if len(notes) != 1 || !slices.Equal(notes[0].Users, []uuid.UUID{assignee}) || notes[0].Kind != NotifySLA {
		t.Fatalf("预警通知：%+v", notes)
	}
	clk.set("2026-12-14 14:01")
	if err := te.e.RunSystemTask(ctx, SLATickTask); err != nil {
		t.Fatal(err)
	}
	if err := te.e.RunSystemTask(ctx, SLATickTask); err != nil {
		t.Fatal(err)
	}
	c := te.clock(t, id)
	if c.Status != slaBreached || te.outboxTypes(t, "breached") != 1 {
		t.Fatalf("超时：%+v %d", c, te.outboxTypes(t, "breached"))
	}
	notes = te.slaNotifications(t)
	if len(notes) != 2 || len(notes[1].Users) != 2 || !slices.Contains(notes[1].Users, sup) {
		t.Fatalf("超时通知：%+v", notes)
	}
	if w.last(t).Values["resolve_sla"] != "breached" {
		t.Fatalf("超时写回：%+v", w.last(t))
	}
	var ev struct {
		Data struct {
			SLA    string         `json:"sla"`
			Record map[string]any `json:"record"`
			Target int64          `json:"targetSeconds"`
		} `json:"data"`
	}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT event FROM `+te.names.SysSchema+`.outbox WHERE event->>'type' LIKE '%.sla.breached'`).Scan(&raw); err != nil {
			return err
		}
		return json.Unmarshal(raw, &ev)
	})
	if ev.Data.SLA != "resolve" || ev.Data.Record["title"] != "网络中断" || ev.Data.Target != 4*3600 {
		t.Fatalf("事件数据：%+v", ev.Data)
	}

	// 删除记录 → 取消计时
	te.recordEvent(t, "deleted", map[string]any{"id": id.String(), "row_version": 1, "title": "网络中断"}, nil)
	te.runJobs(t, 5)
	if c = te.clock(t, id); c.Status != slaBreached {
		t.Fatalf("已超时的记录删除后保留超时状态：%+v", c)
	}
}

func (te *testEnv) slaNotifications(t *testing.T) []Notification {
	t.Helper()
	var out []Notification
	for _, j := range te.jobs(t, KindNotifyDeliver) {
		var n Notification
		if err := json.Unmarshal(j.Payload, &n); err != nil {
			t.Fatal(err)
		}
		if n.Kind == NotifySLA {
			out = append(out, n)
		}
	}
	return out
}

func TestSLAGetCapability(t *testing.T) {
	te, _, clk := newSLAEnv(t)
	id := uuid.New()
	te.recordEvent(t, "created", map[string]any{"id": id.String(), "row_version": 1, "title": "t", "priority": "p2", "status": "new"}, nil)
	te.runJobs(t, 5)
	clk.set("2026-12-14 12:30")
	var h contract.CapabilitySpec
	for _, s := range te.e.AppCapabilities(te.app) {
		if s.ID == te.key+".sla.get" {
			h = s
		}
	}
	if h.Handler == nil {
		t.Fatal("缺少 sla.get")
	}
	p := &contract.Principal{UserID: uuid.New()}
	args, _ := json.Marshal(map[string]any{"object": "ticket", "id": id})
	res, err := h.Handler(context.Background(), &contract.Call{Principal: p, CapabilityID: h.ID, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value)
	var out struct {
		Items []struct {
			Name      string `json:"name"`
			Title     string `json:"title"`
			Status    string `json:"status"`
			Remaining int64  `json:"remainingSeconds"`
			DueAt     string `json:"dueAt"`
		} `json:"items"`
	}
	_ = json.Unmarshal(b, &out)
	if len(out.Items) != 1 || out.Items[0].Title != "解决时限" || out.Items[0].Status != "running" || out.Items[0].Remaining != 16*3600-9000 {
		t.Fatalf("sla.get：%s", b)
	}
	// 可读性检查经 <app>.ticket.get
	calls := te.inv.Calls()
	if len(calls) == 0 || calls[len(calls)-1].Cap != te.key+".ticket.get" || calls[len(calls)-1].P.UserID != p.UserID {
		t.Fatalf("应以调用者身份检查记录可读：%+v", calls)
	}
	te.inv.respond = func(invokedCall) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeNotFound, "记录不存在")
	}
	_, err = h.Handler(context.Background(), &contract.Call{Principal: p, CapabilityID: h.ID, Args: args})
	if ae := contract.AsError(err); ae == nil || ae.Code != contract.CodeNotFound {
		t.Fatalf("不可读：%v", err)
	}
}
