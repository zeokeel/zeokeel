package workflow

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

func approvalResource(name, id, spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"Approval","metadata":{"name":"` + name + `","id":"` + id + `","title":"` + name + `"},"spec":` + spec + `}`
}

type approvalFixture struct {
	*testEnv
	initiator, a1, a2, admin uuid.UUID
	trans                    *transitionsStub
	calls                    *approvedCallsStub
}

type transitionsStub struct {
	mu       sync.Mutex
	err      error
	executed int
	runs     int
	te       *testEnv
}

func (s *transitionsStub) RunApprovedTransition(ctx context.Context, tr ApprovedTransition) error {
	s.mu.Lock()
	s.runs++
	err := s.err
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var ran bool
	if e := appTx(ctx, s.te.e.d.DB, tr.App, false, func(ctx context.Context, tx pgx.Tx, _ store.AppNames) error {
		ok, err := tr.Claim(ctx, tx)
		ran = ok
		return err
	}); e != nil {
		return e
	}
	if ran {
		s.mu.Lock()
		s.executed++
		s.mu.Unlock()
	}
	return nil
}

type approvedCallsStub struct {
	mu    sync.Mutex
	calls []struct {
		P    contract.Principal
		Cap  string
		Args string
		Key  string
	}
	err error
}

func (s *approvedCallsStub) InvokeApproved(_ context.Context, p *contract.Principal, cap string, args json.RawMessage, key string) (*contract.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, struct {
		P    contract.Principal
		Cap  string
		Args string
		Key  string
	}{*p, cap, string(args), key})
	if s.err != nil {
		return nil, s.err
	}
	return &contract.Result{Value: map[string]any{"ok": true}}, nil
}

func newApprovalFixture(t *testing.T, approvals ...string) *approvalFixture {
	t.Helper()
	return newApprovalFixtureIn(t, contract.EnvProd, approvals...)
}

func newApprovalFixtureIn(t *testing.T, envOf contract.Env, approvals ...string) *approvalFixture {
	t.Helper()
	te := newTestEnvIn(t, envOf)
	f := &approvalFixture{testEnv: te, initiator: uuid.New(), a1: uuid.New(), a2: uuid.New(), admin: uuid.New()}
	f.dir.roles["finance"] = []uuid.UUID{f.a1, f.a2}
	f.dir.roles["director"] = []uuid.UUID{f.a1}
	f.dir.admins = []uuid.UUID{f.admin}
	f.trans = &transitionsStub{te: te}
	f.calls = &approvedCallsStub{}
	te.deps.Transitions = f.trans
	te.deps.ApprovedCalls = f.calls
	te.rebuild(t)
	te.publish(t, 1, approvals...)
	return f
}

func (f *approvalFixture) start(t *testing.T, name string, record map[string]any) (uuid.UUID, uuid.UUID) {
	t.Helper()
	rec := uuid.New()
	var id uuid.UUID
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: name, ObjectID: "obj_opp",
			ObjectName: "opportunity", RecordID: rec, Record: record, Transition: "win", Input: map[string]any{"reason": "x"}, Initiator: f.initiator})
		return err
	})
	return id, rec
}

func (f *approvalFixture) instance(t *testing.T, id uuid.UUID) *approvalRow {
	t.Helper()
	var r *approvalRow
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanApproval(tx.QueryRow(ctx, sqlq("approval_get", f.names), id))
		return err
	})
	return r
}

func (f *approvalFixture) tasks(t *testing.T, id uuid.UUID) []taskRow {
	t.Helper()
	var out []taskRow
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlq("task_list", f.names), id)
		if err != nil {
			return err
		}
		out, err = scanTasks(rows)
		return err
	})
	return out
}

func (f *approvalFixture) taskFor(t *testing.T, id, user uuid.UUID) uuid.UUID {
	t.Helper()
	for _, tr := range f.tasks(t, id) {
		if tr.Assignee == user && tr.Status == TaskPending {
			return tr.ID
		}
	}
	t.Fatalf("用户 %s 没有待办任务", user)
	return uuid.Nil
}

func (f *approvalFixture) locked(t *testing.T, rec uuid.UUID) bool {
	t.Helper()
	var locked bool
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		locked, err = f.e.RecordLocked(ctx, tx, f.app, "obj_opp", rec)
		return err
	})
	return locked
}

func (f *approvalFixture) events(t *testing.T) []*CloudEvent {
	t.Helper()
	var out []*CloudEvent
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT event FROM `+f.names.SysSchema+`.outbox ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			rows.Scan(&raw)
			var e CloudEvent
			json.Unmarshal(raw, &e)
			out = append(out, &e)
		}
		return rows.Err()
	})
	return out
}

func (f *approvalFixture) notifications(t *testing.T, user uuid.UUID) []string {
	t.Helper()
	var out []string
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT title FROM platform.notification WHERE user_id = $1 ORDER BY created_at`, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			rows.Scan(&s)
			out = append(out, s)
		}
		return rows.Err()
	})
	return out
}

func p(u uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: u, ClientID: "web-console", Channel: contract.ChannelUI}
}

const twoSteps = `{"object":"opportunity","steps":[
  {"name":"finance","title":"财务","assignees":[{"role":"finance"}],"mode":"any"},
  {"name":"vp","title":"VP","when":"has(self.total) && self.total > 1000000.0","assignees":[{"user":"00000000-0000-7000-8000-0000000000aa"}]}
],"lockRecord":true}`

func TestApprovalAnyModeApprovedAndExecutedOnce(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, rec := f.start(t, "big", map[string]any{"total": 10.0, "name": "小单"})
	inst := f.instance(t, id)
	if inst.Status != ApprovalRunning || *inst.CurrentStep != "finance" || !f.locked(t, rec) {
		t.Fatalf("%+v", inst)
	}
	if ts := f.tasks(t, id); len(ts) != 2 {
		t.Fatalf("应为两位财务各建任务: %+v", ts)
	}
	f.runJobs(t, 5)
	if n := f.notifications(t, f.a1); len(n) != 1 {
		t.Fatalf("审批人应收到待办通知: %v", n)
	}
	if err := f.e.Decide(context.Background(), p(f.a2), f.app, f.taskFor(t, id, f.a1), true, ""); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非审批人本人: %v", err)
	}
	if err := f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), true, "同意"); err != nil {
		t.Fatal(err)
	}
	inst = f.instance(t, id)
	if inst.Status != ApprovalApproved || inst.FinishedAt == nil {
		t.Fatalf("vp 步骤 when 为 false 应跳过，实例 approved: %+v", inst)
	}
	for _, tr := range f.tasks(t, id) {
		if tr.Assignee == f.a2 && tr.Status != TaskCancelled {
			t.Fatal("本步其余任务应取消")
		}
	}
	if !f.locked(t, rec) {
		t.Fatal("approved 但未执行时仍锁定")
	}
	evs := f.events(t)
	if len(evs) != 2 || evs[0].Type != prefix+".approval.requested" || evs[1].Type != prefix+".approval.completed" || evs[1].Subject != f.app+"/big" {
		t.Fatalf("events %+v", evs)
	}
	f.runJobs(t, 10)
	if f.trans.executed != 1 {
		t.Fatalf("流转应执行一次: %d", f.trans.executed)
	}
	inst = f.instance(t, id)
	if inst.ExecutedAt == nil || f.locked(t, rec) {
		t.Fatal("执行后应设置 executed_at 并释放审批锁")
	}
	// approval.execute 重放不重复执行
	jobs := f.jobs(t, KindApprovalExecute)
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued' WHERE id = $1`, jobs[0].ID)
		return err
	})
	f.runJobs(t, 5)
	if f.trans.executed != 1 {
		t.Fatal("重放不应重复执行")
	}
	if n := f.notifications(t, f.initiator); len(n) != 1 {
		t.Fatalf("发起人应收到结果通知: %v", n)
	}
}

func TestApprovalConcurrentDecideAllMode(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("sign", "apv_s", `{"object":"o","steps":[{"name":"f","title":"F","assignees":[{"role":"finance"}],"mode":"all"}]}`))
	for i := 0; i < 5; i++ {
		id, _ := f.start(t, "sign", map[string]any{})
		t1, t2 := f.taskFor(t, id, f.a1), f.taskFor(t, id, f.a2)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Go(func() { errs[0] = f.e.Decide(context.Background(), p(f.a1), f.app, t1, true, "") })
		wg.Go(func() { errs[1] = f.e.Decide(context.Background(), p(f.a2), f.app, t2, true, "") })
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("会签的两个决定都应成功: %v", errs)
		}
		if inst := f.instance(t, id); inst.Status != ApprovalApproved {
			t.Fatalf("会签最后一人的事务必须看到其他人的决定: %+v", inst)
		}
	}
	completed := 0
	for _, e := range f.events(t) {
		if e.Type == prefix+".approval.completed" {
			completed++
		}
	}
	if completed != 5 {
		t.Fatalf("每个实例恰好一个 completed 事件: %d", completed)
	}
}

func TestApprovalConcurrentDecideAnyMode(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("or", "apv_o", `{"object":"o","steps":[{"name":"f","title":"F","assignees":[{"role":"finance"}],"mode":"any"}]}`))
	for i := 0; i < 5; i++ {
		id, _ := f.start(t, "or", map[string]any{})
		t1, t2 := f.taskFor(t, id, f.a1), f.taskFor(t, id, f.a2)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Go(func() { errs[0] = f.e.Decide(context.Background(), p(f.a1), f.app, t1, true, "") })
		wg.Go(func() { errs[1] = f.e.Decide(context.Background(), p(f.a2), f.app, t2, false, "") })
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else if contract.AsError(err).Code != contract.CodeConflict {
				t.Fatalf("后到的决定应返回 conflict: %v", err)
			}
		}
		if ok != 1 {
			t.Fatalf("或签只有先提交的决定生效: %v", errs)
		}
	}
}

func TestApprovalInitiatorExcludedSuspendAndReassign(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("self", "apv_self", `{"object":"o","steps":[{"name":"s","title":"S","assignees":[{"field":"owner_id"}]}]}`))
	id, _ := f.start(t, "self", map[string]any{"owner_id": f.initiator.String()})
	inst := f.instance(t, id)
	if inst.Status != ApprovalSuspended || len(f.tasks(t, id)) != 0 {
		t.Fatalf("发起人不能审批自己的实例，结果为空应挂起: %+v", inst)
	}
	f.runJobs(t, 5)
	if n := f.notifications(t, f.admin); len(n) != 1 {
		t.Fatalf("挂起应通知应用管理员: %v", n)
	}
	ctx := context.Background()
	if err := f.e.Reassign(ctx, p(f.a1), f.app, id, []uuid.UUID{f.a2}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非管理员: %v", err)
	}
	if err := f.e.Reassign(ctx, p(f.admin), f.app, id, []uuid.UUID{f.initiator}); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不能指定发起人: %v", err)
	}
	if err := f.e.Reassign(ctx, p(f.admin), f.app, id, []uuid.UUID{f.a2}); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalRunning {
		t.Fatalf("%+v", inst)
	}
	if err := f.e.Decide(ctx, p(f.a2), f.app, f.taskFor(t, id, f.a2), true, ""); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalApproved {
		t.Fatalf("%+v", inst)
	}
}

func TestApprovalRejectBackToInitiatorReleasesLock(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, rec := f.start(t, "big", map[string]any{})
	if err := f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), false, "不行"); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalRejected || f.locked(t, rec) {
		t.Fatalf("%+v", inst)
	}
	// 记录可以重新发起
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: "big", ObjectID: "obj_opp", RecordID: rec,
			Record: map[string]any{}, Transition: "win", Initiator: f.initiator})
		return err
	})
	// 进行中时再次发起返回 record_locked
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: f.names.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: "big", ObjectID: "obj_opp", RecordID: rec,
			Record: map[string]any{}, Transition: "win", Initiator: f.initiator})
		return err
	})
	if contract.AsError(err).Code != contract.CodeRecordLocked {
		t.Fatalf("%v", err)
	}
}

func TestApprovalBackToPrevious(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("chain", "apv_c", `{"object":"o","onReject":"back_to_previous","steps":[
	  {"name":"one","title":"1","assignees":[{"role":"director"}]},
	  {"name":"two","title":"2","assignees":[{"user":"00000000-0000-7000-8000-0000000000bb"}]}]}`))
	two := uuid.MustParse("00000000-0000-7000-8000-0000000000bb")
	id, _ := f.start(t, "chain", map[string]any{})
	ctx := context.Background()
	if err := f.e.Decide(ctx, p(f.a1), f.app, f.taskFor(t, id, f.a1), true, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.e.Decide(ctx, p(two), f.app, f.taskFor(t, id, two), false, ""); err != nil {
		t.Fatal(err)
	}
	inst := f.instance(t, id)
	if inst.Status != ApprovalRunning || *inst.CurrentStep != "one" {
		t.Fatalf("应回到上一步: %+v", inst)
	}
	f.taskFor(t, id, f.a1)
}

func TestApprovalWithdraw(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	ctx := context.Background()
	id, rec := f.start(t, "big", map[string]any{})
	if err := f.e.Withdraw(ctx, p(f.a1), f.app, id); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("只有发起人可以撤回: %v", err)
	}
	if err := f.e.Withdraw(ctx, p(f.initiator), f.app, id); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalWithdrawn || f.locked(t, rec) {
		t.Fatalf("%+v", inst)
	}
	if err := f.e.Decide(ctx, p(f.a1), f.app, f.tasks(t, id)[0].ID, true, ""); contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("撤回后决定应 conflict: %v", err)
	}
}

func TestApprovalWithdrawAfterDecisionRejected(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("sign", "apv_s", `{"object":"o","steps":[{"name":"f","title":"F","assignees":[{"role":"finance"}],"mode":"all"}]}`))
	ctx := context.Background()
	id, _ := f.start(t, "sign", map[string]any{})
	if err := f.e.Decide(ctx, p(f.a1), f.app, f.taskFor(t, id, f.a1), true, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.e.Withdraw(ctx, p(f.initiator), f.app, id); contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("%v", err)
	}
}

func TestApprovalTransfer(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("d", "apv_d", `{"object":"o","steps":[{"name":"s","title":"S","assignees":[{"role":"director"}]}]}`))
	ctx := context.Background()
	id, _ := f.start(t, "d", map[string]any{})
	tk := f.taskFor(t, id, f.a1)
	if err := f.e.Transfer(ctx, p(f.a1), f.app, tk, f.initiator, ""); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不能转给发起人: %v", err)
	}
	if err := f.e.Transfer(ctx, p(f.a1), f.app, tk, f.a2, "请代审"); err != nil {
		t.Fatal(err)
	}
	if err := f.e.Decide(ctx, p(f.a2), f.app, f.taskFor(t, id, f.a2), true, ""); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalApproved {
		t.Fatalf("%+v", inst)
	}
}

func TestApprovalSingleMultipleAndResolvers(t *testing.T) {
	mgr, lead := uuid.New(), uuid.New()
	f := newApprovalFixture(t, approvalResource("r", "apv_r", `{"object":"o","steps":[{"name":"s","title":"S","assignees":[
	  {"managerOf":"self.owner_id"},{"departmentLeaderOf":"self.owner_id"},{"expr":"self.extras"},{"managerOf":"self.missing"}]}]}`))
	owner := uuid.New()
	f.dir.managers[owner] = mgr
	f.dir.leaders[owner] = lead
	extra := uuid.New()
	id, _ := f.start(t, "r", map[string]any{"owner_id": owner.String(), "extras": []any{extra.String()}})
	got := map[uuid.UUID]bool{}
	for _, tr := range f.tasks(t, id) {
		got[tr.Assignee] = true
	}
	if len(got) != 3 || !got[mgr] || !got[lead] || !got[extra] {
		t.Fatalf("审批人解析错误: %v", got)
	}
	var n int
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+f.names.SysSchema+`.audit WHERE capability_id = 'approval.single_multiple' AND chain_seq IS NOT NULL AND hash IS NOT NULL`).Scan(&n)
	})
	if n != 1 {
		t.Fatal("single 解析出多人应写审计并接入哈希链（第 10.8.1 节）")
	}
	// 按 any 处理：一人同意即完成
	if err := f.e.Decide(context.Background(), p(mgr), f.app, f.taskFor(t, id, mgr), true, ""); err != nil {
		t.Fatal(err)
	}
	if inst := f.instance(t, id); inst.Status != ApprovalApproved {
		t.Fatalf("%+v", inst)
	}
}

// 能力型审批冻结调用者 Principal，审批通过后以发起人身份、approval:<id> 幂等键执行。
// 原 MCP 外部调用者路径（6b01ef5 之前的用例）与 Agent 任务路径（AllowedCaps/AgentOrigin 一并冻结）都要覆盖。
func TestCapabilityApprovalExecutesFrozenCall(t *testing.T) {
	cases := []struct {
		name   string
		caller func(app string, initiator uuid.UUID) *contract.Principal
		check  func(app string, fp *contract.Principal) bool
	}{
		{
			name: "MCP 调用者",
			caller: func(app string, initiator uuid.UUID) *contract.Principal {
				return &contract.Principal{UserID: initiator, ClientID: "mcp-client", Scopes: []string{"app:x:write"}, Channel: contract.ChannelMCP}
			},
			check: func(app string, fp *contract.Principal) bool {
				return fp.ClientID == "mcp-client" && fp.Channel == contract.ChannelMCP && len(fp.AllowedCaps) == 0 && fp.AgentOrigin == ""
			},
		},
		{
			name: "Agent 任务",
			caller: func(app string, initiator uuid.UUID) *contract.Principal {
				return &contract.Principal{UserID: initiator, ClientID: "agent:task-1", Scopes: []string{"app:x:write"}, Channel: contract.ChannelAgent,
					AllowedCaps: []string{app + ".pay.run"}, AgentOrigin: contract.AgentOriginUserDirective}
			},
			check: func(app string, fp *contract.Principal) bool {
				return fp.ClientID == "agent:task-1" && fp.Channel == contract.ChannelAgent && len(fp.AllowedCaps) == 1 &&
					fp.AllowedCaps[0] == app+".pay.run" && fp.AgentOrigin == contract.AgentOriginUserDirective
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newApprovalFixture(t)
			caller := tc.caller(f.app, f.initiator)
			res, err := f.e.StartCapabilityApproval(context.Background(), &contract.Call{CapabilityID: f.app + ".pay.run", Principal: caller,
				Args: json.RawMessage(`{"amount":5}`), ArgsHash: "h"})
			if err != nil {
				t.Fatal(err)
			}
			v := res.Value.(map[string]any)
			if v["status"] != "pending_approval" {
				t.Fatalf("%+v", v)
			}
			id := uuid.MustParse(v["approvalInstanceId"].(string))
			inst := f.instance(t, id)
			if inst.RecordID != nil || inst.FrozenCall == nil || !tc.check(f.app, &contract.Principal{ClientID: inst.FrozenCall.Principal.ClientID, Channel: inst.FrozenCall.Principal.Channel,
				AllowedCaps: inst.FrozenCall.Principal.AllowedCaps, AgentOrigin: inst.FrozenCall.Principal.AgentOrigin}) || inst.ApprovalID != "builtin:capability_pay_run" {
				t.Fatalf("%+v", inst)
			}
			if err := f.e.Decide(context.Background(), p(f.admin), f.app, f.taskFor(t, id, f.admin), true, ""); err != nil {
				t.Fatal(err)
			}
			f.runJobs(t, 10)
			if len(f.calls.calls) != 1 {
				t.Fatalf("calls %+v", f.calls.calls)
			}
			c := f.calls.calls[0]
			if c.P.UserID != f.initiator || !tc.check(f.app, &c.P) || c.Cap != f.app+".pay.run" ||
				c.Args != `{"amount": 5}` && c.Args != `{"amount":5}` || c.Key != "approval:"+id.String() {
				t.Fatalf("应以发起人身份、approval:<id> 幂等键执行: %+v", c)
			}
			if inst := f.instance(t, id); inst.ExecutedAt == nil {
				t.Fatal("执行成功后设置 executed_at")
			}
		})
	}
}

func TestApprovalExecutePermanentAndTransientFailures(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("d", "apv_d", `{"object":"o","steps":[{"name":"s","title":"S","assignees":[{"role":"director"}]}]}`))
	ctx := context.Background()
	// 永久性错误：approved_failed，释放锁，通知发起人
	f.trans.err = contract.Errorf(contract.CodeRuleViolated, "guard 不再满足")
	id, rec := f.start(t, "d", map[string]any{})
	f.e.Decide(ctx, p(f.a1), f.app, f.taskFor(t, id, f.a1), true, "")
	f.runJobs(t, 10)
	if inst := f.instance(t, id); inst.Status != ApprovalApprovedFailed || f.locked(t, rec) {
		t.Fatalf("%+v", inst)
	}
	if n := f.notifications(t, f.initiator); len(n) == 0 {
		t.Fatal("应通知发起人")
	}
	// 暂时性错误：按任务重试，不改变实例状态；耗尽后 approved_failed
	f.trans.err = contract.Errorf(contract.CodeUnavailable, "db down")
	id2, _ := f.start(t, "d", map[string]any{})
	f.e.Decide(ctx, p(f.a1), f.app, f.taskFor(t, id2, f.a1), true, "")
	f.e.DispatchApp(ctx, f.app)
	f.runJobs(t, 1)
	if inst := f.instance(t, id2); inst.Status != ApprovalApproved {
		t.Fatalf("暂时性错误不改变实例状态: %+v", inst)
	}
	var job *queue.Job
	for _, j := range f.jobs(t, KindApprovalExecute) {
		if string(j.Payload) != "" && j.Status == queue.StatusQueued {
			job = j
		}
	}
	if job == nil {
		t.Fatal("应重新排队")
	}
	f.runJobs(t, 20)
	if inst := f.instance(t, id2); inst.Status != ApprovalApprovedFailed {
		t.Fatalf("重试耗尽后应 approved_failed: %+v", inst)
	}
}

// TestApprovalExecuteBusinessMessage：审批通过后的执行因过账约束失败（如 "预算余额不足"，rule_violated）时，
// 实例置为 approved_failed 并释放审批锁，发起人通知的正文是 data 返回的业务文案（ADR-065，第 11.5.2 节第 4 条）。
func TestApprovalExecuteBusinessMessage(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("d", "apv_d", `{"object":"o","steps":[{"name":"s","title":"S","assignees":[{"role":"director"}]}]}`))
	ctx := context.Background()
	f.trans.err = contract.Errorf(contract.CodeRuleViolated, "预算余额不足")
	id, rec := f.start(t, "d", map[string]any{})
	if err := f.e.Decide(ctx, p(f.a1), f.app, f.taskFor(t, id, f.a1), true, ""); err != nil {
		t.Fatalf("审批决定本身应成功（执行在任务中异步进行）: %v", err)
	}
	f.runJobs(t, 10)
	if inst := f.instance(t, id); inst.Status != ApprovalApprovedFailed || f.locked(t, rec) {
		t.Fatalf("%+v", inst)
	}
	var body string
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT body FROM platform.notification WHERE user_id = $1 AND title LIKE '审批已通过但执行失败%' ORDER BY created_at DESC LIMIT 1`,
			f.initiator).Scan(&body)
	})
	if body != "预算余额不足" {
		t.Fatalf("通知正文 = %q", body)
	}
}
