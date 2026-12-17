package workflow

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type effectRow struct {
	Kind, Source, Target string
	Summary              map[string]any
}

func (te *testEnv) effects(t *testing.T) []effectRow {
	t.Helper()
	var out []effectRow
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, source, target, summary FROM `+te.names.SysSchema+`.intercepted_effect ORDER BY at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r effectRow
			var b []byte
			if err := rows.Scan(&r.Kind, &r.Source, &r.Target, &b); err != nil {
				return err
			}
			_ = json.Unmarshal(b, &r.Summary)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out
}

// 第 6.20.4 节、第 11.9 节：测试环境中的 Webhook 不发出请求，记 intercepted_effect（URL 去掉查询串）。
func TestTestEnvWebhookIntercepted(t *testing.T) {
	te := newTestEnvIn(t, contract.EnvTest)
	te.withOutbound(t)
	ep := newFakeEndpoint(t)
	te.publish(t, 1, webhookApp(ep.srv.URL+"/hooks?token=abc"))
	te.emit(t, "x.y", te.key+"/o", map[string]any{"n": 1})
	te.runJobs(t, 5)
	if n := len(ep.requests()); n != 0 {
		t.Fatalf("测试环境不得发出 Webhook 请求：%d", n)
	}
	ef := te.effects(t)
	if len(ef) != 1 || ef[0].Kind != "webhook" || ef[0].Source != "erp" || ef[0].Target != ep.srv.URL+"/hooks" {
		t.Fatalf("%+v", ef)
	}
	if ef[0].Summary["eventType"] != "x.y" {
		t.Fatalf("摘要：%v", ef[0].Summary)
	}
	if jobs := te.jobs(t, KindWebhookDeliver); len(jobs) != 1 || jobs[0].Status != "succeeded" || jobs[0].Env != contract.EnvTest {
		t.Fatalf("投递任务成功结束：%+v", jobs)
	}
}

// call: http 不发出请求，返回 {status: 200, body: null, intercepted: true}，流程继续执行。
func TestTestEnvCallHTTPIntercepted(t *testing.T) {
	te := newTestEnvIn(t, contract.EnvTest)
	te.withOutbound(t)
	ep := newFakeEndpoint(t)
	te.publish(t, 1, connectorResource("erp", `{"baseUrl":"`+ep.srv.URL+`/api","auth":{"type":"bearer","secretRef":"nope"},"allowedPaths":["/orders/*"]}`),
		wfResource("h", "flw_h", flowSpec(te.key, `{"type": "x.y"}`, `[
	  {"h": {"call": "http", "with": {"method": "post", "endpoint": "`+ep.srv.URL+`/api/orders/new", "query": {"q": "1"}, "body": {"a": 1}, "output": "response"}}},
	  {"s": {"set": {"st": "${ output.status }", "i": "${ output.intercepted }"}}}]`)))
	in := te.runOne(t, map[string]any{})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	if out := instanceOutput(t, in).(map[string]any); out["st"] != 200.0 || out["i"] != true {
		t.Fatalf("模拟结果：%v", out)
	}
	if len(ep.requests()) != 0 {
		t.Fatal("测试环境不得发出 call: http 请求")
	}
	ef := te.effects(t)
	if len(ef) != 1 || ef[0].Kind != "http" || ef[0].Source != "erp" || ef[0].Target != ep.srv.URL+"/api/orders/new" {
		t.Fatalf("%+v", ef)
	}
	if ef[0].Summary["method"] != "POST" {
		t.Fatalf("%v", ef[0].Summary)
	}
}

// call: zeokeel：本应用能力在测试环境执行；其他应用的 query 读正式版；其他应用与平台的 mutation 被拦截
// （platform.notification.send 除外）。
func TestTestEnvCrossAppCalls(t *testing.T) {
	te := newTestEnvIn(t, contract.EnvTest)
	te.caps["hr.emp.query"] = [2]bool{true, false}
	te.caps["hr.emp.create"] = [2]bool{false, true}
	te.caps["platform.user.create"] = [2]bool{false, true}
	te.caps["platform.notification.send"] = [2]bool{false, true}
	te.caps[te.key+".x.create"] = [2]bool{false, true}
	te.publish(t, 1, wfResource("c", "flw_c", flowSpec(te.key, `{"type": "x.y"}`, `[
	  {"own": {"call": "zeokeel", "with": {"capability": "`+te.key+`.x.create", "args": {}}}},
	  {"q": {"call": "zeokeel", "with": {"capability": "hr.emp.query", "args": {}}}},
	  {"m": {"call": "zeokeel", "with": {"capability": "hr.emp.create", "args": {"name": "x"}}}},
	  {"n": {"call": "zeokeel", "with": {"capability": "platform.notification.send", "args": {"title": "t"}}}},
	  {"pm": {"call": "zeokeel", "with": {"capability": "platform.user.create", "args": {"username": "x"}}}},
	  {"s": {"set": {"i": "${ output.intercepted }"}}}]`)))
	in := te.runOne(t, map[string]any{})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	if out := instanceOutput(t, in).(map[string]any); out["i"] != true {
		t.Fatalf("被拦截的调用返回 intercepted = true：%v", out)
	}
	got := map[string]contract.Env{}
	for _, c := range te.inv.Calls() {
		got[c.Cap] = c.P.Env
		if c.P.App != te.key {
			t.Errorf("Principal.App 应为应用 key：%q", c.P.App)
		}
	}
	want := map[string]contract.Env{te.key + ".x.create": contract.EnvTest, "hr.emp.query": contract.EnvProd, "platform.notification.send": contract.EnvTest}
	if len(got) != len(want) {
		t.Fatalf("调用：%v", got)
	}
	for k, v := range want {
		if e, ok := got[k]; !ok || e != v {
			t.Errorf("%s：%q（期望 %q）", k, e, v)
		}
	}
	ef := te.effects(t)
	if len(ef) != 2 || ef[0].Kind != "cross_app_call" || ef[0].Target != "hr.emp.create" || ef[1].Kind != "platform_call" || ef[1].Target != "platform.user.create" {
		t.Fatalf("%+v", ef)
	}
	if !strings.HasPrefix(ef[0].Source, "flw_c") {
		t.Fatalf("source = 流程稳定 ID：%q", ef[0].Source)
	}
}

// 第 6.20.4 节、第 11.5.1 节：测试环境中不是成员的审批人改派给发起人，substituted_for 记原审批人，被替代的人不收到通知。
func TestTestEnvApprovalSubstitution(t *testing.T) {
	f := newApprovalFixtureIn(t, contract.EnvTest, approvalResource("big", "apv_big", twoSteps))
	f.dir.outsider = map[uuid.UUID]bool{f.a2: true}
	id, _ := f.start(t, "big", map[string]any{"total": 10.0, "name": "小单"})
	type sub struct{ assignee, substitutedFor *uuid.UUID }
	var got []sub
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT assignee_id, substituted_for FROM `+f.names.SysSchema+`.approval_task WHERE instance_id = $1 ORDER BY created_at, id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s sub
			if err := rows.Scan(&s.assignee, &s.substitutedFor); err != nil {
				return err
			}
			got = append(got, s)
		}
		return rows.Err()
	})
	var direct, substituted int
	for _, s := range got {
		switch {
		case *s.assignee == f.a1 && s.substitutedFor == nil:
			direct++
		case *s.assignee == f.initiator && s.substitutedFor != nil && *s.substitutedFor == f.a2:
			substituted++
		default:
			t.Errorf("意外的任务：%v %v", *s.assignee, s.substitutedFor)
		}
	}
	if direct != 1 || substituted != 1 {
		t.Fatalf("任务：%d %d", direct, substituted)
	}
	// 审批任务输出带 substitutedFor（approval.list_tasks / approval.get）
	out, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.initiator), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	items := out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["substitutedFor"] != f.a2.String() {
		t.Fatalf("list_tasks：%v", out)
	}
	out, err = callCap(t, f.e, f.app, "approval.get", p(f.initiator), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	var subs []any
	for _, x := range out["tasks"].([]any) {
		subs = append(subs, x.(map[string]any)["substitutedFor"])
	}
	if !slices.Contains(subs, any(f.a2.String())) || !slices.Contains(subs, nil) {
		t.Fatalf("approval.get：%v", subs)
	}
	f.runJobs(t, 5)
	if n := f.notifications(t, f.a2); len(n) != 0 {
		t.Fatalf("被替代的人不收到通知：%v", n)
	}
	if n := f.notifications(t, f.a1); len(n) != 1 || !strings.HasPrefix(n[0], TestTitlePrefix) {
		t.Fatalf("测试环境通知带前缀：%v", n)
	}
}

// 第 6.20.4 节：流程以系统身份发起的流转审批（例如模板中 "提交后自动进入审批" 的流程），发起人是系统用户，
// 不能代审批；不是成员的审批人改派给记录负责人（owner_id），即提交记录的人。
func TestTestEnvApprovalSubstitutionSystemInitiator(t *testing.T) {
	f := newApprovalFixtureIn(t, contract.EnvTest, approvalResource("big", "apv_big", twoSteps))
	f.dir.outsider = map[uuid.UUID]bool{f.a2: true}
	f.initiator = contract.SystemUserID
	owner := uuid.New()
	id, _ := f.start(t, "big", map[string]any{"total": 10.0, "name": "小单", "owner_id": owner.String()})
	for _, tk := range f.tasks(t, id) {
		if tk.SubstitutedFor == nil {
			continue
		}
		if *tk.SubstitutedFor != f.a2 || tk.Assignee != owner {
			t.Fatalf("系统发起时改派给记录负责人：assignee=%v substitutedFor=%v", tk.Assignee, *tk.SubstitutedFor)
		}
		return
	}
	t.Fatalf("没有改派的任务：%+v", f.tasks(t, id))
}
