package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 事件触发的定时任务（第 21.13.2 节，ADR-284～286）的 PG 19 集成测试。

// fakeRoutineSource 模拟以员工身份查询记录：visible 为员工可读且满足条件的记录；记下每次调用。
type fakeRoutineSource struct {
	mu      sync.Mutex
	visible map[uuid.UUID]string // 记录 ID → 标题
	due     []RoutineRecordRef
	deny    bool
	err     error // 非 nil 时返回该错误（模拟数据源暂时不可用）
	calls   []fakeRoutineCall
}

type fakeRoutineCall struct {
	User        uuid.UUID
	App, Object string
	Filter      string
	Limit       int
	Channel     contract.Channel
	Origin      string
	Caps        []string
}

func (f *fakeRoutineSource) QueryRecords(_ context.Context, p *contract.Principal, app, object string, filter json.RawMessage, limit int) (string, []RoutineRecordRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeRoutineCall{User: p.UserID, App: app, Object: object, Filter: string(filter), Limit: limit, Channel: p.Channel, Origin: p.AgentOrigin, Caps: p.AllowedCaps})
	if f.deny {
		return "", nil, contract.Errorf(contract.CodeForbidden, "没有权限")
	}
	if f.err != nil {
		return "", nil, f.err
	}
	if strings.Contains(string(filter), `"field":"id"`) {
		for id, title := range f.visible {
			if strings.Contains(string(filter), id.String()) {
				return "合同", []RoutineRecordRef{{ID: id, Title: title}}, nil
			}
		}
		return "合同", nil, nil
	}
	return "合同", f.due, nil
}

func (e *testEnv) createEventRoutine(t *testing.T, p *contract.Principal, trigger map[string]any, extra map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"name": "签约跟进", "instruction": "给客户发一封感谢邮件草稿", "trigger": trigger}
	for k, v := range extra {
		args[k] = v
	}
	return e.mustRoutineCall(t, p, "platform.agent.routine.create", args)
}

func TestRoutineRecordTriggerFiresOnceAndRespectsCondition(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	src := &fakeRoutineSource{visible: map[uuid.UUID]string{}}
	e.svc.SetRoutineRecordSource(src)
	app := "c" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	u := e.seedUser(t, uniq("rt_ev"))
	p := principal(u)
	out := e.createEventRoutine(t, p, map[string]any{
		"kind": "record", "app": app, "object": "contract", "events": []string{"created", "updated"}, "fields": []string{"stage"},
		"filter": map[string]any{"field": "stage", "op": "eq", "value": "signed"},
		"labels": map[string]any{"app": "客户管理", "object": "合同", "fields": "状态", "filter": "状态 等于 已签约"},
	}, nil)
	if out["description"] != "当「合同」新建或修改时，且 状态 等于 已签约" || out["nextRunAt"] != nil || out["perRecordDaily"].(float64) != 1 {
		t.Fatalf("create = %v", out)
	}
	if tr := out["trigger"].(map[string]any); tr["kind"] != "record" || tr["app"] != app {
		t.Fatalf("trigger = %v", tr)
	}
	id := uuid.MustParse(out["id"].(string))
	// 保存时以员工身份试查过一次：只允许这一个查询能力，按员工指令口径（只读、低风险，不弹确认卡）
	if len(src.calls) != 1 || src.calls[0].User != u || src.calls[0].Channel != contract.ChannelAgent ||
		src.calls[0].Origin != contract.AgentOriginUserDirective ||
		len(src.calls[0].Caps) != 1 || src.calls[0].Caps[0] != app+".contract.query" {
		t.Fatalf("保存时应以员工身份试查：%+v", src.calls)
	}
	targets, err := e.svc.RoutineRecordTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !containsStr(targets, app+"/contract") {
		t.Fatalf("targets = %v", targets)
	}

	rec := uuid.Must(uuid.NewV7())
	ev := RoutineEvent{EventID: uuid.NewString(), App: app, Object: "contract", Type: "created", RecordID: rec, Time: time.Now()}
	// 员工不可读 / 不满足条件：不触发、不写记录
	if n, err := e.svc.RoutineRecordEvent(ctx, ev); err != nil || n != 0 {
		t.Fatalf("不可读时 n=%d err=%v", n, err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 0 {
		t.Fatal("不可读的记录不应写运行记录")
	}
	last := src.calls[len(src.calls)-1]
	if !strings.Contains(last.Filter, rec.String()) || !strings.Contains(last.Filter, `"stage"`) || last.Limit != 1 {
		t.Fatalf("判定应带 id 与条件：%+v", last)
	}
	// 可读且满足：触发一次
	src.visible[rec] = "华东项目合同"
	n, err := e.svc.RoutineRecordEvent(ctx, ev)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	var taskID uuid.UUID
	var subject string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT task_id, subject_title FROM platform.agent_routine_run WHERE routine_id = $1 AND trigger = 'event' AND status = 'running'`, id).Scan(&taskID, &subject)
	})
	if subject != "合同「华东项目合同」" {
		t.Fatalf("subject = %q", subject)
	}
	task, err := e.svc.GetTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Source[0] != SourceRoutine || task.Origin != TaskOriginAutonomous || !strings.Contains(task.Goal, "触发原因：合同「华东项目合同」已新建") {
		t.Fatalf("task source=%v origin=%s goal=%q", task.Source, task.Origin, task.Goal)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1 AND content->0->>'text' LIKE '定时任务「签约跟进」被触发：合同「华东项目合同」已新建%' AND result->'trigger'->>'recordId' = $2`, task.ConversationID, rec.String()); c != 1 {
		t.Fatal("对话中应写入触发消息")
	}
	// 同一事件重放：不重复
	if n, _ := e.svc.RoutineRecordEvent(ctx, ev); n != 0 {
		t.Fatal("同一事件不应重复触发")
	}
	// 同一记录当天再次修改（stage 变化）：每天最多 1 次，静默丢弃
	ev2 := ev
	ev2.EventID, ev2.Type, ev2.Changed = uuid.NewString(), "updated", []string{"stage"}
	if n, _ := e.svc.RoutineRecordEvent(ctx, ev2); n != 0 {
		t.Fatal("同一记录每天最多触发 1 次")
	}
	// 只关注 stage：改了别的字段不触发（也不判定）
	rec2 := uuid.Must(uuid.NewV7())
	src.visible[rec2] = "华南合同"
	before := len(src.calls)
	if n, _ := e.svc.RoutineRecordEvent(ctx, RoutineEvent{EventID: uuid.NewString(), App: app, Object: "contract", Type: "updated", RecordID: rec2, Changed: []string{"amount"}}); n != 0 {
		t.Fatal("改了未限定的字段不应触发")
	}
	if len(src.calls) != before {
		t.Fatal("事件不相关时不应查询")
	}
	// 测试环境的事件不触发
	if n, _ := e.svc.RoutineRecordEvent(ctx, RoutineEvent{EventID: uuid.NewString(), App: app + "@test", Object: "contract", Type: "created", RecordID: rec2}); n != 0 {
		t.Fatal("测试环境不触发")
	}
	// 每员工每小时上限：设为 1，第二条记录写 skipped
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('agent.event_triggers_per_hour', '1', now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = 'agent.event_triggers_per_hour'`) })
	if n, _ := e.svc.RoutineRecordEvent(ctx, RoutineEvent{EventID: uuid.NewString(), App: app, Object: "contract", Type: "created", RecordID: rec2}); n != 0 {
		t.Fatal("超出每小时上限不应建任务")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND status = 'skipped' AND error LIKE '%触发过于频繁%' AND subject_title = '合同「华南合同」'`, id); c != 1 {
		t.Fatal("超出上限应记一条可见的跳过")
	}
	// 记录触发不能手动运行
	_, err = e.routineCall(t, p, "platform.agent.routine.run_now", map[string]any{"routineId": id.String()})
	wantCode(t, err, contract.CodeConflict)
	// get 的运行记录带触发对象
	got := e.mustRoutineCall(t, p, "platform.agent.routine.get", map[string]any{"routineId": id.String()})
	runs := got["runs"].([]any)
	if len(runs) != 2 || runs[1].(map[string]any)["trigger"] != "event" || runs[1].(map[string]any)["subjectTitle"] != "合同「华东项目合同」" {
		t.Fatalf("runs = %v", runs)
	}
	// 暂停后不在匹配清单
	e.mustRoutineCall(t, p, "platform.agent.routine.pause", map[string]any{"routineId": id.String()})
	targets, _ = e.svc.RoutineRecordTargets(ctx)
	if containsStr(targets, app+"/contract") {
		t.Fatal("暂停后不应匹配")
	}
}

func TestRoutineRecordTriggerSaveRejectedWhenUnreadable(t *testing.T) {
	e := newTestEnv(t)
	e.svc.SetRoutineRecordSource(&fakeRoutineSource{deny: true})
	p := principal(e.seedUser(t, uniq("rt_deny")))
	_, err := e.routineCall(t, p, "platform.agent.routine.create", map[string]any{"name": "x", "instruction": "y",
		"trigger": map[string]any{"kind": "record", "app": "crm", "object": "contract", "events": []string{"created"}}})
	wantCode(t, err, contract.CodeValidationFailed)
	if !strings.Contains(err.Error(), "查看权限") {
		t.Fatalf("应提示没有权限：%v", err)
	}
}

func TestRoutineDateTriggerFiresPerRecord(t *testing.T) {
	now := time.Now()
	// 固定本次测试的时钟：否则 RoutineTick 与下面的期望值各自取 time.Now()，跨上海零点时日期会差一天。
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	r1, r2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	src := &fakeRoutineSource{due: []RoutineRecordRef{{ID: r1, Title: "A 合同"}, {ID: r2, Title: "B 合同"}}}
	e.svc.SetRoutineRecordSource(src)
	p := principal(e.seedUser(t, uniq("rt_date")))
	out := e.createEventRoutine(t, p, map[string]any{
		"kind": "date", "app": "crm", "object": "contract", "field": "end_date", "fieldType": "date", "daysBefore": 7,
		"labels": map[string]any{"object": "合同", "field": "到期日"},
	}, map[string]any{"schedule": map[string]any{"kind": "daily", "time": "08:30"}, "timezone": "Asia/Shanghai"})
	if out["description"] != "「合同」的 到期日 前 7 天（每天 08:30 检查）" || out["nextRunAt"] == nil {
		t.Fatalf("create = %v", out)
	}
	id := uuid.MustParse(out["id"].(string))
	e.exec(t, `UPDATE platform.agent_routine SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, id)
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND trigger = 'event' AND status = 'running' AND task_id IS NOT NULL`, id); c != 2 {
		t.Fatalf("应为两条到期记录各建一个任务，实际 %d", c)
	}
	want := now.In(mustLoc(t, "Asia/Shanghai")).AddDate(0, 0, 7).Format("2006-01-02")
	last := src.calls[len(src.calls)-1]
	if !strings.Contains(last.Filter, `"end_date","op":"eq","value":"`+want+`"`) || last.Limit != 50 {
		t.Fatalf("到期查询 = %+v", last)
	}
	// 立即检查一次：同一天已触发过，不重复
	res := e.mustRoutineCall(t, p, "platform.agent.routine.run_now", map[string]any{"routineId": id.String()})
	if res["checked"] != true || res["fired"].(float64) != 0 {
		t.Fatalf("run_now = %v", res)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 2 {
		t.Fatalf("同一天不应重复：%d", c)
	}
}

func TestRoutineTodoTriggerFiresForNewTodos(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("rt_todo"))
	p := principal(u)
	insertTodo := func(source, title string, at time.Time) uuid.UUID {
		id := uuid.Must(uuid.NewV7())
		app, system := any("crm"), any(nil)
		if source == "external" {
			app, system = nil, "oa"
		}
		e.exec(t, `INSERT INTO platform.todo (id, user_id, source, app_key, system, ref_id, title, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'open', $8, $8)`, id, u, source, app, system, id.String(), title, at)
		return id
	}
	insertTodo("approval", "旧审批", time.Now().Add(-time.Hour)) // 建定时任务之前的不补
	out := e.createEventRoutine(t, p, map[string]any{"kind": "todo", "source": "approval"}, nil)
	if out["description"] != "收到新的审批待办时" || out["nextRunAt"] != nil {
		t.Fatalf("create = %v", out)
	}
	id := uuid.MustParse(out["id"].(string))
	time.Sleep(10 * time.Millisecond)
	insertTodo("approval", "报销单 #12 待审批", time.Now())
	insertTodo("cc", "抄送给你", time.Now())
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1 AND trigger = 'event' AND subject_title = '审批待办「报销单 #12 待审批」'`, id); c != 1 {
		t.Fatal("新的审批待办应触发一次")
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 1 {
		t.Fatal("只触发审批来源的新待办")
	}
	// 再 tick 不重复
	if _, err := e.svc.RoutineTick(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.count(t, `SELECT count(*) FROM platform.agent_routine_run WHERE routine_id = $1`, id); c != 1 {
		t.Fatal("同一待办不应重复触发")
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
