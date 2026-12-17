package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 组织审批人、并行、抄送、退回、委托与审批人填写字段（ADR-072～075）。

func (f *approvalFixture) pr(u uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: u, ClientID: "web", Channel: contract.ChannelUI}
}

func (f *approvalFixture) decide(t *testing.T, id, user uuid.UUID, approve bool) {
	t.Helper()
	if err := f.e.Decide(context.Background(), f.pr(user), f.app, f.taskFor(t, id, user), approve, ""); err != nil {
		t.Fatalf("%s 决定: %v", user, err)
	}
}

// pendingSteps 返回待办任务 "步骤/分支:审批人下标" 的描述，便于断言。
func (f *approvalFixture) pending(t *testing.T, id uuid.UUID) map[uuid.UUID]string {
	t.Helper()
	out := map[uuid.UUID]string{}
	for _, tr := range f.tasks(t, id) {
		if tr.Status == TaskPending {
			out[tr.Assignee] = tr.Step + "/" + tr.Branch
		}
	}
	return out
}

func TestApprovalManagerChainUntilLevel(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("chain", "apv_chain", `{"object":"opportunity","steps":[
 {"name":"line","title":"逐级","assignees":[{"managerChain":{"untilLevel":"self.amount > 20000.0 ? 7 : 5"}}]},
 {"name":"fin","title":"财务","assignees":[{"user":"`+uuid.NewString()+`"}]}]}`))
	m1, m2, m3 := uuid.New(), uuid.New(), uuid.New()
	f.dir.managers[f.initiator], f.dir.managers[m1], f.dir.managers[m2] = m1, m2, m3
	f.dir.levels[m1], f.dir.levels[m2], f.dir.levels[m3] = 3, 5, 7

	id, _ := f.start(t, "chain", map[string]any{"amount": 100.0})
	if p := f.pending(t, id); p[m1] != "line#1/" || len(p) != 1 {
		t.Fatalf("第一级给直属上级：%v", p)
	}
	f.decide(t, id, m1, true)
	if p := f.pending(t, id); p[m2] != "line#2/" {
		t.Fatalf("第二级：%v", p)
	}
	f.decide(t, id, m2, true)
	if cur := f.instance(t, id).CurrentStep; cur == nil || *cur != "fin" {
		t.Fatalf("职级 5 截止后进入下一步：%v", cur)
	}
	// get 中链式子步骤带 chainOf，原步骤不再出现
	out, err := callCap(t, f.e, f.app, "approval.get", f.pr(f.initiator), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	steps := out["steps"].([]any)
	if len(steps) != 3 || steps[0].(map[string]any)["chainOf"] != "line" || steps[0].(map[string]any)["status"] != "done" {
		t.Fatalf("get 步骤：%v", steps)
	}

	// 金额大时审到职级 7
	id2, _ := f.startOther(t, "chain", map[string]any{"amount": 30000.0})
	f.decide(t, id2, m1, true)
	f.decide(t, id2, m2, true)
	if p := f.pending(t, id2); p[m3] != "line#3/" {
		t.Fatalf("金额大时到第三级：%v", p)
	}
}

// startOther 以新记录发起（同一记录同时只能有一个进行中的实例）。
func (f *approvalFixture) startOther(t *testing.T, name string, record map[string]any) (uuid.UUID, uuid.UUID) {
	t.Helper()
	return f.start(t, name, record)
}

func TestApprovalChainEmptySuspends(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("chain", "apv_chain", `{"object":"opportunity","steps":[
 {"name":"line","title":"逐级","assignees":[{"managerChain":{"maxLevels":2}}]}]}`))
	id, _ := f.start(t, "chain", map[string]any{})
	if st := f.instance(t, id).Status; st != ApprovalSuspended {
		t.Fatalf("没有上级时挂起：%s", st)
	}
}

func TestApprovalLeaderChainAndOrgAssignees(t *testing.T) {
	sup, cfo, l1, l2 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	f := newApprovalFixture(t, approvalResource("org", "apv_org", `{"object":"opportunity","steps":[
 {"name":"leaders","title":"部门负责人","assignees":[{"leaderChain":{"department":"self.dept","maxLevels":2,"includeSupervisor":true}}]},
 {"name":"cfo","title":"CFO","assignees":[{"position":{"code":"CFO"}}]}]}`))
	f.dir.deptLeader["d1"], f.dir.deptLeader["d0"] = l1, l2
	f.dir.deptParent["d1"] = "d0"
	f.dir.supervisor["d1"] = sup
	f.dir.positions["CFO"] = []uuid.UUID{cfo}
	id, _ := f.start(t, "org", map[string]any{"dept": "d1"})
	for _, u := range []uuid.UUID{l1, l2, sup, cfo} {
		f.decide(t, id, u, true)
	}
	if st := f.instance(t, id).Status; st != ApprovalApproved {
		t.Fatalf("逐级负责人 + 分管领导 + 岗位：%s", st)
	}
}

func TestApprovalParallelJoin(t *testing.T) {
	leader, fa, fb := uuid.New(), uuid.New(), uuid.New()
	spec := func(join string) string {
		return `{"object":"opportunity","steps":[{"name":"meet","title":"会审","join":"` + join + `","parallel":[
 {"name":"dept","assignees":[{"departmentLeader":{"department":"self.dept"}}]},
 {"name":"fin","mode":"any","assignees":[{"roleInDepartment":{"role":"finance_bp","department":"self.dept"}}]}]}]}`
	}
	f := newApprovalFixture(t, approvalResource("pall", "apv_pall", spec("all")), approvalResource("pany", "apv_pany", spec("any")))
	f.dir.deptLeader["d1"] = leader
	f.dir.roleInDept["finance_bp/d1"] = []uuid.UUID{fa, fb}

	id, _ := f.start(t, "pall", map[string]any{"dept": "d1"})
	if p := f.pending(t, id); p[leader] != "meet/dept" || p[fa] != "meet/fin" || p[fb] != "meet/fin" {
		t.Fatalf("每个分支创建任务：%v", p)
	}
	f.decide(t, id, fa, true)
	if p := f.pending(t, id); len(p) != 1 || p[leader] == "" {
		t.Fatalf("或签分支完成后取消分支内其余待办，另一分支仍待办：%v", p)
	}
	if st := f.instance(t, id).Status; st != ApprovalRunning {
		t.Fatalf("join all 未全部完成：%s", st)
	}
	f.decide(t, id, leader, true)
	if st := f.instance(t, id).Status; st != ApprovalApproved {
		t.Fatalf("join all 全部完成：%s", st)
	}

	id2, _ := f.start(t, "pany", map[string]any{"dept": "d1"})
	f.decide(t, id2, leader, true)
	if st := f.instance(t, id2).Status; st != ApprovalApproved || len(f.pending(t, id2)) != 0 {
		t.Fatalf("join any 任一分支完成：%s %v", st, f.pending(t, id2))
	}

	id3, _ := f.start(t, "pall", map[string]any{"dept": "d1"})
	f.decide(t, id3, fb, false)
	if st := f.instance(t, id3).Status; st != ApprovalRejected {
		t.Fatalf("任一分支拒绝即拒绝：%s", st)
	}
}

func TestApprovalCC(t *testing.T) {
	watcher, ender := uuid.New(), uuid.New()
	f := newApprovalFixture(t, approvalResource("cc", "apv_cc", `{"object":"opportunity","steps":[
 {"name":"a","title":"A","assignees":[{"role":"director"}],"cc":[{"user":"`+watcher.String()+`"}]},
 {"name":"b","title":"B","assignees":[{"user":"`+uuid.NewString()+`"}],"cc":[{"field":"owner_id"}],"ccOn":"finished"}]}`))
	id, _ := f.start(t, "cc", map[string]any{"owner_id": ender.String()})
	var cc []taskRow
	for _, tr := range f.tasks(t, id) {
		if tr.Kind == TaskKindCC {
			cc = append(cc, tr)
		}
	}
	if len(cc) != 1 || cc[0].Assignee != watcher || cc[0].Status != TaskCC {
		t.Fatalf("进入步骤时抄送：%+v", cc)
	}
	// 抄送不在待办中，可在 kind=cc 中看到，查看详情后为已读
	out, err := callCap(t, f.e, f.app, "approval.list_tasks", f.pr(watcher), `{}`)
	if err != nil || len(out["items"].([]any)) != 0 {
		t.Fatalf("抄送不是待办：%v %v", out, err)
	}
	out, err = callCap(t, f.e, f.app, "approval.list_tasks", f.pr(watcher), `{"kind":"cc"}`)
	if err != nil || len(out["items"].([]any)) != 1 || out["items"].([]any)[0].(map[string]any)["status"] != "pending" {
		t.Fatalf("抄送列表（未读）：%v %v", out, err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.get", f.pr(watcher), `{"id":"`+id.String()+`"}`); err != nil {
		t.Fatalf("抄送人可以查看：%v", err)
	}
	out, _ = callCap(t, f.e, f.app, "approval.list_tasks", f.pr(watcher), `{"kind":"cc"}`)
	if out["items"].([]any)[0].(map[string]any)["status"] != "read" {
		t.Fatalf("查看后已读：%v", out)
	}
	if err := f.e.Decide(context.Background(), f.pr(watcher), f.app, cc[0].ID, true, ""); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("抄送不能审批：%v", err)
	}
	f.decide(t, id, f.a1, false)
	n := 0
	for _, tr := range f.tasks(t, id) {
		if tr.Kind == TaskKindCC && tr.Assignee == ender {
			n++
		}
	}
	if n != 0 {
		t.Fatal("没有经过的步骤不抄送")
	}
}

func TestApprovalCCOnFinished(t *testing.T) {
	ender := uuid.New()
	f := newApprovalFixture(t, approvalResource("cc", "apv_cc", `{"object":"opportunity","steps":[
 {"name":"a","title":"A","assignees":[{"role":"director"}],"cc":[{"field":"owner_id"}],"ccOn":"approved"}]}`))
	id, _ := f.start(t, "cc", map[string]any{"owner_id": ender.String()})
	if len(f.tasks(t, id)) != 1 {
		t.Fatal("ccOn approved 进入时不抄送")
	}
	f.decide(t, id, f.a1, true)
	found := false
	for _, tr := range f.tasks(t, id) {
		found = found || (tr.Kind == TaskKindCC && tr.Assignee == ender)
	}
	if !found {
		t.Fatal("通过时抄送")
	}
}

func TestApprovalReturnToAnyPrevious(t *testing.T) {
	ua, ub, uc := uuid.New(), uuid.New(), uuid.New()
	f := newApprovalFixture(t, approvalResource("ret", "apv_ret", fmt.Sprintf(`{"object":"opportunity","onReject":{"to":"any_previous","resubmit":"to_returner"},"dedupe":"adjacent","steps":[
 {"name":"a","title":"A","assignees":[{"user":"%s"}]},{"name":"b","title":"B","assignees":[{"user":"%s"}]},{"name":"c","title":"C","assignees":[{"user":"%s"}]}]}`, ua, ub, uc)))
	id, rec := f.start(t, "ret", map[string]any{})
	f.decide(t, id, ua, true)
	f.decide(t, id, ub, true)
	// get 给出可退回的步骤
	out, err := callCap(t, f.e, f.app, "approval.get", f.pr(uc), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if rt := out["returnTargets"].([]any); len(rt) != 3 || rt[0].(map[string]any)["step"] != "initiator" || rt[1].(map[string]any)["step"] != "a" {
		t.Fatalf("returnTargets：%v", rt)
	}
	if _, err := callCap(t, f.e, f.app, "approval.return_to", f.pr(uc), `{"taskId":"`+f.taskFor(t, id, uc).String()+`","step":"a","comment":"重填"}`); err != nil {
		t.Fatal(err)
	}
	if p := f.pending(t, id); len(p) != 1 || p[ua] != "a/" {
		t.Fatalf("重新进入目标步骤：%v", p)
	}
	superseded := 0
	for _, tr := range f.tasks(t, id) {
		if tr.SupersededAt != nil {
			superseded++
		}
	}
	if superseded != 3 {
		t.Fatalf("目标到当前步骤之间的任务作废：%d", superseded)
	}
	f.decide(t, id, ua, true)
	if p := f.pending(t, id); p[ub] != "b/" {
		t.Fatalf("退回后再次经过 b（作废的同意不参与去重）：%v", p)
	}
	f.decide(t, id, ub, true)
	// 退回发起人：实例 rejected；重新提交从退回人所在步骤开始
	if err := f.e.ReturnTo(context.Background(), f.pr(uc), f.app, f.taskFor(t, id, uc), "initiator", ""); err != nil {
		t.Fatal(err)
	}
	if st := f.instance(t, id).Status; st != ApprovalRejected {
		t.Fatalf("退回发起人：%s", st)
	}
	out, _ = callCap(t, f.e, f.app, "approval.get", f.pr(f.initiator), `{"id":"`+id.String()+`"}`)
	if rs := out["returns"].([]any); len(rs) != 2 || rs[1].(map[string]any)["toStep"] != "initiator" {
		t.Fatalf("退回历史：%v", rs)
	}
	var id2 uuid.UUID
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id2, err = f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: "ret", ObjectID: "obj_opp",
			ObjectName: "opportunity", RecordID: rec, Record: map[string]any{}, Transition: "win", Initiator: f.initiator})
		return err
	})
	if p := f.pending(t, id2); len(p) != 1 || p[uc] != "c/" {
		t.Fatalf("resubmit to_returner：%v", p)
	}
	// 不能退回到未完成的步骤
	if err := f.e.ReturnTo(context.Background(), f.pr(uc), f.app, f.taskFor(t, id2, uc), "b", ""); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("未完成的步骤：%v", err)
	}
}

func TestApprovalReturnNotAllowed(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("plain", "apv_plain", `{"object":"opportunity","steps":[{"name":"a","title":"A","assignees":[{"role":"director"}]}]}`))
	id, _ := f.start(t, "plain", map[string]any{})
	if err := f.e.ReturnTo(context.Background(), f.pr(f.a1), f.app, f.taskFor(t, id, f.a1), "initiator", ""); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("未声明 any_previous 时不能 returnTo：%v", err)
	}
}

func TestApprovalDedupeAdjacentSkipsSamePerson(t *testing.T) {
	u := uuid.New()
	te := newApprovalFixture(t)
	te.publish(t, 2, approvalResource("dd", "apv_dd", fmt.Sprintf(`{"object":"opportunity","dedupe":"adjacent","selfApprove":"skip","steps":[
 {"name":"a","title":"A","assignees":[{"user":"%s"}]},{"name":"b","title":"B","assignees":[{"user":"%s"}]},
 {"name":"self","title":"本人","assignees":[{"field":"owner_id"}]}]}`, u, u)))
	id, _ := te.start(t, "dd", map[string]any{"owner_id": te.initiator.String()})
	te.decide(t, id, u, true)
	if st := te.instance(t, id).Status; st != ApprovalApproved {
		t.Fatalf("相邻同一人只审一次、只剩发起人的步骤跳过：%s %v", st, te.pending(t, id))
	}
}

func TestApprovalDelegate(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("dl", "apv_dl", `{"object":"opportunity","steps":[{"name":"a","title":"A","assignees":[{"role":"director"}]}]}`),
		approvalResource("nodl", "apv_nodl", `{"object":"opportunity","allowDelegate":false,"steps":[{"name":"a","title":"A","assignees":[{"role":"director"}]}]}`))
	f.dir.delegates[f.a1] = f.a2
	id, _ := f.start(t, "dl", map[string]any{})
	ts := f.tasks(t, id)
	if len(ts) != 1 || ts[0].Assignee != f.a2 || ts[0].DelegatedFrom == nil || *ts[0].DelegatedFrom != f.a1 {
		t.Fatalf("委托期内待办给受托人：%+v", ts)
	}
	out, err := callCap(t, f.e, f.app, "approval.list_tasks", f.pr(f.a1), `{"delegated":true}`)
	if err != nil || len(out["items"].([]any)) != 1 {
		t.Fatalf("我委托的：%v %v", out, err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.get", f.pr(f.a1), `{"id":"`+id.String()+`"}`); err != nil {
		t.Fatalf("原审批人可以查看：%v", err)
	}
	f.decide(t, id, f.a2, true)
	id2, _ := f.start(t, "nodl", map[string]any{})
	if ts := f.tasks(t, id2); ts[0].Assignee != f.a1 {
		t.Fatalf("allowDelegate: false：%+v", ts)
	}
	// 受托人是发起人时不委托
	f.dir.delegates[f.a1] = f.initiator
	id3, _ := f.start(t, "dl", map[string]any{})
	if ts := f.tasks(t, id3); ts[0].Assignee != f.a1 {
		t.Fatalf("不委托给发起人：%+v", ts)
	}
}

// fieldsStub 实现 ApproverFieldsWriter：在应用事务中调用 Claim 并记录写入的字段。
type fieldsStub struct {
	*transitionsStub
	mu     sync.Mutex
	writes []map[string]any
}

func (s *fieldsStub) ApplyApproverFields(ctx context.Context, f ApproverFields) error {
	return appTx(ctx, s.te.e.d.DB, f.App, false, func(ctx context.Context, tx pgx.Tx, _ store.AppNames) error {
		ok, err := f.Claim(ctx, tx)
		if err != nil || !ok {
			return err
		}
		s.mu.Lock()
		s.writes = append(s.writes, f.Values)
		s.mu.Unlock()
		return nil
	})
}

func TestApprovalEditableFields(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("ef", "apv_ef", `{"object":"opportunity","steps":[
 {"name":"cfo","title":"CFO","assignees":[{"role":"director"}],"editableFields":["pay_date","pay_method"],"approverRequired":["pay_date"]}]}`))
	fs := &fieldsStub{transitionsStub: f.trans}
	f.deps.Transitions = fs
	f.rebuild(t)
	id, _ := f.start(t, "ef", map[string]any{})
	task := f.taskFor(t, id, f.a1)
	call := func(args string) error {
		_, err := callCap(t, f.e, f.app, "approval.decide", f.pr(f.a1), args)
		return err
	}
	if err := call(`{"taskId":"` + task.String() + `","decision":"approve"}`); contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("必填字段：%v", err)
	}
	if err := call(`{"taskId":"` + task.String() + `","decision":"approve","fieldValues":{"amount":1}}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不可填写的字段：%v", err)
	}
	if st := f.instance(t, id).Status; st != ApprovalRunning || len(fs.writes) != 0 {
		t.Fatal("失败时不写入、不决定")
	}
	out, err := callCap(t, f.e, f.app, "approval.get", f.pr(f.a1), `{"id":"`+id.String()+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if s := out["steps"].([]any)[0].(map[string]any); fmt.Sprint(s["editableFields"]) != "[pay_date pay_method]" {
		t.Fatalf("get 给出可填字段：%v", s)
	}
	if err := call(`{"taskId":"` + task.String() + `","decision":"approve","fieldValues":{"pay_date":"2026-12-31"}}`); err != nil {
		t.Fatal(err)
	}
	if st := f.instance(t, id).Status; st != ApprovalApproved || len(fs.writes) != 1 || fs.writes[0]["pay_date"] != "2026-12-31" {
		t.Fatalf("写入字段并通过：%s %v", st, fs.writes)
	}
	tr := f.tasks(t, id)[0]
	b, _ := json.Marshal(tr.FieldValues)
	if string(b) != `{"pay_date":"2026-12-31"}` {
		t.Fatalf("任务记录填写的字段：%s", b)
	}
}
