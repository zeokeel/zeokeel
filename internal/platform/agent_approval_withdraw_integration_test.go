package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeApprovalWithdrawer 记录平台对审批实例的系统撤回（ADR-296）。
type fakeApprovalWithdrawer struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakeApprovalWithdrawer) WithdrawAgentApproval(_ context.Context, app string, id uuid.UUID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, app+"|"+id.String()+"|"+reason)
	return f.err
}

func (f *fakeApprovalWithdrawer) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type withdrawClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *withdrawClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *withdrawClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// waitOnApproval 让任务在审批流（或本人确认）上等待：running → 回合 + 未决调用 → waiting_approval。
func waitOnApproval(t *testing.T, e *testEnv, typ WaitingType, waitID, capID string) *Task {
	t.Helper()
	ctx := context.Background()
	user := e.seedUser(t, uniq("appr_wd_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", capID, `{"id":"c1"}`)
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: capID, SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: typ, ID: waitID}}); err != nil {
		t.Fatal(err)
	}
	return task
}

// ADR-296 第 2 条：等审批流满 24 小时 → 以 approval_expired 回灌模型（任务回 running），并以系统身份撤回审批实例。
func TestAgentApprovalExpiredResumesAndWithdraws(t *testing.T) {
	clk := &withdrawClock{t: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	e := newTestEnv(t, func(d *Deps) { d.Now = clk.Now })
	wd := &fakeApprovalWithdrawer{}
	e.svc.SetAgentApprovalWithdrawer(wd)
	ctx := context.Background()
	apprID := uuid.Must(uuid.NewV7())
	task := waitOnApproval(t, e, WaitingApproval, apprID.String(), "crm.contract.publish")

	clk.add(23 * time.Hour)
	if ids, err := e.svc.ExpireWaitingTasks(ctx, 50); err != nil || containsID(ids, task.ID) {
		t.Fatalf("未到期不应处理: %v %v", ids, err)
	}
	clk.add(2 * time.Hour)
	ids, err := e.svc.ExpireWaitingTasks(ctx, 50)
	if err != nil || !containsID(ids, task.ID) {
		t.Fatalf("到期应处理该任务: %v %v", ids, err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning || cur.WaitingFor != nil {
		t.Fatalf("审批过期应回灌并回到 running（由模型告诉员工）: state=%s err=%+v", cur.State, cur.Error)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 1 || turns[0].State != TurnDone || !strings.Contains(string(turns[0].ToolCalls[0].Result), "approval_expired") {
		t.Fatalf("应回写 approval_expired 结果: %+v", turns)
	}
	if got := wd.got(); len(got) != 1 || got[0] != "crm|"+apprID.String()+"|agent_expired" {
		t.Fatalf("应以系统身份撤回审批实例: %v", got)
	}
}

// 回灌失败（旧回合缺少持久化响应，无法配对）时退回 blocked(timeout)，审批实例仍撤回。
func TestAgentApprovalExpiredFallbackBlocked(t *testing.T) {
	clk := &withdrawClock{t: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	e := newTestEnv(t, func(d *Deps) { d.Now = clk.Now })
	wd := &fakeApprovalWithdrawer{}
	e.svc.SetAgentApprovalWithdrawer(wd)
	ctx := context.Background()
	user := e.seedUser(t, uniq("appr_fb_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	// 不记录 assistant tool_use 响应：回灌时配对校验失败
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	apprID := uuid.Must(uuid.NewV7())
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: apprID.String()}}); err != nil {
		t.Fatal(err)
	}
	clk.add(25 * time.Hour)
	if _, err := e.svc.ExpireWaitingTasks(ctx, 50); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonTimeout {
		t.Fatalf("回灌失败应退回 blocked(timeout): state=%s err=%+v", cur.State, cur.Error)
	}
	if got := wd.got(); len(got) != 1 || !strings.HasSuffix(got[0], "|agent_expired") {
		t.Fatalf("审批实例仍应撤回: %v", got)
	}
}

// ADR-296 第 3 条：等待审批流的任务进入终态（取消）→ 留撤回标记 → 维护撤回审批实例并清除标记；撤回失败保留标记下轮重试。
// 本人确认（confirmation）不产生撤回标记。
func TestAgentTaskEndedWithdrawsApproval(t *testing.T) {
	e := newTestEnv(t)
	wd := &fakeApprovalWithdrawer{err: errors.New("暂时不可用")}
	e.svc.SetAgentApprovalWithdrawer(wd)
	ctx := context.Background()
	apprID := uuid.Must(uuid.NewV7())
	task := waitOnApproval(t, e, WaitingApproval, apprID.String(), "crm.contract.publish")
	conf := waitOnApproval(t, e, WaitingConfirmation, uuid.Must(uuid.NewV7()).String(), "crm.contract.publish")
	for _, id := range []uuid.UUID{task.ID, conf.ID} {
		if _, err := e.svc.CancelTask(ctx, id, nil); err != nil {
			t.Fatal(err)
		}
	}
	marker := func(id uuid.UUID) int {
		return e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND used ? 'approvalWithdraw'`, id)
	}
	if marker(task.ID) != 1 || marker(conf.ID) != 0 {
		t.Fatalf("撤回标记：审批流=%d（应 1），本人确认=%d（应 0）", marker(task.ID), marker(conf.ID))
	}
	if n := e.svc.WithdrawPendingAgentApprovals(ctx, 50); n != 0 || marker(task.ID) != 1 {
		t.Fatalf("撤回失败应保留标记: n=%d marker=%d", n, marker(task.ID))
	}
	wd.mu.Lock()
	wd.err = nil
	wd.mu.Unlock()
	if n := e.svc.WithdrawPendingAgentApprovals(ctx, 50); n < 1 || marker(task.ID) != 0 {
		t.Fatalf("撤回成功应清除标记: n=%d marker=%d", n, marker(task.ID))
	}
	want := "crm|" + apprID.String() + "|agent_task_ended"
	if got := wd.got(); !slices.Contains(got, want) {
		t.Fatalf("撤回参数 = %v，期望包含 %s", got, want)
	}
}

func containsID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
