package workflow

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type recordsStub struct {
	views []RecordView
}

func (r *recordsStub) ApprovalRecord(_ context.Context, _ *contract.Principal, _, _ string, id uuid.UUID, v RecordView) (map[string]any, error) {
	r.views = append(r.views, v)
	return map[string]any{"id": id.String(), "view": string(v)}, nil
}

// 第 11.5.2 节第 10 条：approval.get 的记录摘要按查看者身份选择可见范围。
func TestApprovalGetRecordViews(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	rs := &recordsStub{}
	f.deps.Records = rs
	f.rebuild(t)
	id, _ := f.start(t, "big", map[string]any{"name": "单"})
	get := func(u uuid.UUID) (map[string]any, error) {
		return callCap(t, f.e, f.app, "approval.get", p(u), `{"id":"`+id.String()+`"}`)
	}
	cases := []struct {
		who  uuid.UUID
		want RecordView
	}{{f.a1, ViewAssignee}, {f.initiator, ViewSelf}, {f.admin, ViewAdmin}}
	for _, c := range cases {
		g, err := get(c.who)
		if err != nil {
			t.Fatal(err)
		}
		if rec := g["record"].(map[string]any); rec["view"] != string(c.want) {
			t.Fatalf("%v: %v", c.want, rec)
		}
	}
	// 审批人决定之后（任务不再 pending）只看到 titleField
	if err := f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), true, ""); err != nil {
		t.Fatal(err)
	}
	g, err := get(f.a1)
	if err != nil || g["record"].(map[string]any)["view"] != string(ViewTitle) {
		t.Fatal(g, err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.get", p(f.a1), `{"id":"`+uuid.NewString()+`"}`); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的实例: %v", err)
	}
}

func TestApprovalCapsWithdrawTransferReassign(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps), approvalResource("nobody", "apv_n",
		`{"object":"opportunity","steps":[{"name":"s","assignees":[{"role":"ghost"}]}]}`))
	id, _ := f.start(t, "big", map[string]any{})
	if _, err := callCap(t, f.e, f.app, "approval.withdraw", p(f.a1), `{"id":"`+id.String()+`"}`); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非发起人撤回: %v", err)
	}
	other := uuid.New()
	tr, err := callCap(t, f.e, f.app, "approval.transfer", p(f.a1), `{"taskId":"`+f.taskFor(t, id, f.a1).String()+`","to":"`+other.String()+`","comment":"出差"}`)
	if err != nil || tr["status"] != ApprovalRunning {
		t.Fatal(tr, err)
	}
	if f.taskFor(t, id, other) == uuid.Nil {
		t.Fatal("转交后受让人应有待办")
	}
	if _, err := callCap(t, f.e, f.app, "approval.transfer", p(other), `{"taskId":"`+f.taskFor(t, id, other).String()+`","to":"`+f.initiator.String()+`"}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不能转交给发起人: %v", err)
	}
	w, err := callCap(t, f.e, f.app, "approval.withdraw", p(f.initiator), `{"id":"`+id.String()+`"}`)
	if err != nil || w["status"] != ApprovalWithdrawn {
		t.Fatal(w, err)
	}
	// 挂起的实例：只有应用管理员能指定审批人
	sid, _ := f.start(t, "nobody", map[string]any{})
	if f.instance(t, sid).Status != ApprovalSuspended {
		t.Fatal("应挂起")
	}
	args := `{"id":"` + sid.String() + `","assignees":["` + f.a2.String() + `"]}`
	if _, err := callCap(t, f.e, f.app, "approval.reassign", p(f.a1), args); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非管理员: %v", err)
	}
	r, err := callCap(t, f.e, f.app, "approval.reassign", p(f.admin), args)
	if err != nil || r["status"] != ApprovalRunning {
		t.Fatal(r, err)
	}
	// 审批中心 "已挂起" 页签（ADR-110）：应用管理员按 list_instances {role: all, status: suspended} 列出挂起的实例，指定审批人后不再列出
	suspendedIDs := func() []string {
		l, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.admin), `{"role":"all","status":"suspended"}`)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range l["items"].([]any) {
			ids = append(ids, it.(map[string]any)["id"].(string))
		}
		return ids
	}
	if ids := suspendedIDs(); len(ids) != 0 {
		t.Fatalf("指定审批人后不应再挂起: %v", ids)
	}
	sid2, _ := f.start(t, "nobody", map[string]any{})
	if ids := suspendedIDs(); len(ids) != 1 || ids[0] != sid2.String() {
		t.Fatalf("已挂起列表: %v", ids)
	}
	if _, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.a1), `{"role":"all","status":"suspended"}`); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非管理员查看全部: %v", err)
	}
}

func TestApprovalListTasksDoneAndObjectFilter(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, _ := f.start(t, "big", map[string]any{})
	if l, _ := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"objectId":"obj_other"}`); len(l["items"].([]any)) != 0 {
		t.Fatalf("对象过滤: %v", l)
	}
	if l, _ := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"objectId":"obj_opp"}`); len(l["items"].([]any)) != 1 {
		t.Fatalf("对象过滤: %v", l)
	}
	if err := f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), true, "好"); err != nil {
		t.Fatal(err)
	}
	if l, _ := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{}`); len(l["items"].([]any)) != 0 {
		t.Fatalf("已处理的不在待办中: %v", l)
	}
	l, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{"status":"done"}`)
	if err != nil || len(l["items"].([]any)) != 1 {
		t.Fatal(l, err)
	}
	if it := l["items"].([]any)[0].(map[string]any); it["status"] != TaskApproved || it["comment"] != "好" {
		t.Fatal(it)
	}
	// a2 的任务在 any 模式下被取消：不在已处理列表中
	if l, _ := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a2), `{"status":"done"}`); len(l["items"].([]any)) != 0 {
		t.Fatal(l)
	}
	if a, _ := callCap(t, f.e, f.app, "approval.list_instances", p(f.admin), `{"role":"all","status":"approved"}`); len(a["items"].([]any)) != 1 {
		t.Fatal(a)
	}
	if a, _ := callCap(t, f.e, f.app, "approval.list_instances", p(f.admin), `{"role":"all","status":"running"}`); len(a["items"].([]any)) != 0 {
		t.Fatal(a)
	}
}

func TestFlowCapabilitiesNotFoundAndForbidden(t *testing.T) {
	te := newTestEnv(t)
	admin, user := uuid.New(), uuid.New()
	te.dir.admins = []uuid.UUID{admin}
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	missing := `{"id":"` + uuid.NewString() + `"}`
	for _, c := range []string{"flow.get", "flow.cancel"} {
		if _, err := callCap(t, te.e, te.app, c, p(user), missing); contract.AsError(err).Code != contract.CodeForbidden {
			t.Fatalf("%s 非管理员: %v", c, err)
		}
		if _, err := callCap(t, te.e, te.app, c, p(admin), missing); contract.AsError(err).Code != contract.CodeNotFound {
			t.Fatalf("%s 不存在: %v", c, err)
		}
	}
	if l, err := callCap(t, te.e, te.app, "flow.list", p(admin), `{"workflow":"nope"}`); err != nil || len(l["items"].([]any)) != 0 {
		t.Fatal(l, err)
	}
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 5)
	id := te.instances(t)[0].ID
	// 已结束的实例不能再取消：返回其当前状态
	c, err := callCap(t, te.e, te.app, "flow.cancel", p(admin), `{"id":"`+id.String()+`"}`)
	if err != nil || c["status"] != FlowCompleted {
		t.Fatal(c, err)
	}
}

func TestJobCancelByOtherUserNotFound(t *testing.T) {
	te := newTestEnv(t)
	owner := uuid.New()
	id := enqueueUserJob(t, te, owner)
	if _, err := callCap(t, te.e, te.app, "job.cancel", p(uuid.New()), `{"id":"`+id.String()+`"}`); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	c, err := callCap(t, te.e, te.app, "job.cancel", p(owner), `{"id":"`+id.String()+`"}`)
	if err != nil || c["status"] != "cancelled" {
		t.Fatal(c, err)
	}
}

func TestAppCapabilitiesTiersAndAnnotations(t *testing.T) {
	e, _ := New(Deps{DB: nilBeginner{}, Defs: NewCatalog(nil, testEngine, "paas.example.com")})
	tiers := map[string]contract.Tier{}
	for _, s := range e.AppCapabilities("crm") {
		tiers[s.ID] = s.Tier
		destructive := s.ID == "crm.job.cancel" || s.ID == "crm.flow.cancel"
		if s.Annotations.Destructive != destructive {
			t.Fatalf("%s destructive = %v", s.ID, s.Annotations.Destructive)
		}
		if !s.Expose.MCP || !s.Expose.UI {
			t.Fatalf("%s 应同时暴露给 MCP 与界面", s.ID)
		}
		if s.Kind == contract.KindMutation && s.Risk != contract.RiskMedium {
			t.Fatalf("%s 风险", s.ID)
		}
	}
	for id, want := range map[string]contract.Tier{"crm.approval.decide": contract.TierCore, "crm.approval.transfer": contract.TierExtended,
		"crm.approval.add_signer": contract.TierExtended, "crm.flow.list": contract.TierExtended} {
		if tiers[id] != want {
			t.Fatalf("%s tier = %q", id, tiers[id])
		}
	}
}

// 第 8.3.1 节：应用开发者可以查看流程实例（flow.list / get），不能取消（flow.cancel 只给负责人与业务管理员）。
func TestFlowCapabilitiesDeveloper(t *testing.T) {
	te := newTestEnv(t)
	dev := uuid.New()
	te.dir.devs = []uuid.UUID{dev}
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	if _, err := callCap(t, te.e, te.app, "flow.list", p(dev), `{}`); err != nil {
		t.Fatalf("开发者查看流程：%v", err)
	}
	missing := `{"id":"` + uuid.NewString() + `"}`
	if _, err := callCap(t, te.e, te.app, "flow.get", p(dev), missing); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("开发者 flow.get：%v", err)
	}
	if _, err := callCap(t, te.e, te.app, "flow.cancel", p(dev), missing); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("开发者不能取消流程：%v", err)
	}
}
