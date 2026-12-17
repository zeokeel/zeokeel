package platform

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

// worker 循环（第 20.3.6、20.3.9 节）：Tick 领取并执行任务（fake model + 真实 DB）、维护扫描、在途心跳、优雅退出。

func TestAgentWorkerTickRunsClaimedTasks(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_wk_u"))
	conv := e.seedAgentConversation(t, user)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("任务一完成"), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("任务二完成"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	t1 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	t2 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 2, Tick: 10 * time.Millisecond, Heartbeat: 20 * time.Millisecond, Lease: 2 * time.Second})
	res, err := wk.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if res.Claimed != 2 || res.Processed != 2 || res.Failed != 0 {
		t.Fatalf("Tick 统计 = %+v", res)
	}
	for _, id := range []uuid.UUID{t1.ID, t2.ID} {
		cur, err := e.svc.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if cur.State != TaskDone {
			t.Fatalf("任务 %s 状态 = %s，want done", id, cur.State)
		}
	}
	// 第二轮 Tick：没有待领取任务，不重复执行。
	res2, err := wk.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Claimed != 0 || model.callCount() != 2 {
		t.Fatalf("第二轮 Tick = %+v，模型调用 %d", res2, model.callCount())
	}
}

// TestAgentWorkerMaintenance：Tick 内的 MarkStalledTasks / ExpireWaitingTasks / RecoverOrphanTasks 维护扫描。
func TestAgentWorkerMaintenance(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_wk_m"))
	conv := e.seedAgentConversation(t, user)
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &agentFakeModel{}, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})

	mkRunning := func(lease time.Time) *Task {
		tk := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	// 1) 心跳超 2 分钟（租约未过期）→ MarkStalledTasks → blocked(stalled)。
	stalled := mkRunning(now.Add(10 * time.Minute))
	e.exec(t, `UPDATE platform.agent_task SET heartbeat_at = $2 WHERE id = $1`, stalled.ID, now.Add(-3*time.Minute))
	// 2) waiting_user 到期（TTL 30 分钟）→ 第一次 Tick（now）未到期；推进时钟后第二次 Tick 转 blocked(timeout)。
	waiting := mkRunning(now.Add(10 * time.Minute))
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: waiting.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q1"}}); err != nil {
		t.Fatal(err)
	}
	// 3) 孤儿（running + 租约过期 + 有副作用无结果的回合）→ RecoverOrphanTasks → blocked(incomplete_effect)。
	orphan := mkRunning(now.Add(-time.Minute))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: orphan.ID, Request: []byte(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, orphan.ID, 1, []TurnToolCall{{ID: "c1", CapabilityID: "mail.send", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}

	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 2, Tick: 10 * time.Millisecond, Heartbeat: 20 * time.Millisecond, Lease: 2 * time.Second})
	res, err := wk.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick(1): %v", err)
	}
	if !slices.Contains(res.MarkedStalled, stalled.ID) {
		t.Fatalf("MarkedStalled = %v，应含 %s", res.MarkedStalled, stalled.ID)
	}
	if len(res.ExpiredWaiting) != 0 {
		t.Fatalf("now 时 waiting 尚未到期: %v", res.ExpiredWaiting)
	}
	if res.Recovered < 1 {
		t.Fatalf("Recovered = %d，应恢复孤儿任务", res.Recovered)
	}
	curStalled, _ := e.svc.GetTask(ctx, stalled.ID)
	if curStalled.State != TaskBlocked || curStalled.Error == nil || curStalled.Error.Reason != ReasonStalled {
		t.Fatalf("心跳超时任务 = %+v error=%+v", curStalled, curStalled.Error)
	}
	curWaiting, _ := e.svc.GetTask(ctx, waiting.ID)
	if curWaiting.State != TaskWaitingUser {
		t.Fatalf("未到期 waiting 不应被改动: %s", curWaiting.State)
	}
	curOrphan, _ := e.svc.GetTask(ctx, orphan.ID)
	if curOrphan.State != TaskBlocked || curOrphan.Error == nil || curOrphan.Error.Reason != ReasonIncompleteEffect {
		t.Fatalf("孤儿任务 = %+v error=%+v", curOrphan, curOrphan.Error)
	}

	// 推进 8 小时 1 分：waiting_user 到期（ADR-244） → 第二次 Tick 转 blocked(timeout)；其余任务均已 blocked（不占并行槽、不领取）。
	now = now.Add(8*time.Hour + time.Minute)
	res2, err := wk.Tick(ctx)
	if err != nil {
		t.Fatalf("Tick(2): %v", err)
	}
	if !slices.Contains(res2.ExpiredWaiting, waiting.ID) {
		t.Fatalf("ExpiredWaiting = %v，应含 %s", res2.ExpiredWaiting, waiting.ID)
	}
	curWaiting, _ = e.svc.GetTask(ctx, waiting.ID)
	if curWaiting.State != TaskBlocked || curWaiting.Error == nil || curWaiting.Error.Reason != ReasonTimeout {
		t.Fatalf("等待到期任务 = %+v error=%+v", curWaiting, curWaiting.Error)
	}
	if res2.Claimed != 0 {
		t.Fatalf("无 queued/running+lease NULL 任务，不应领取: %+v", res2)
	}
}

// TestAgentWorkerHeartbeat：在途任务按心跳间隔续租（不会因租约过期被判 stalled/孤儿）。
func TestAgentWorkerHeartbeat(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("agent_wk_hb"))
	conv := e.seedAgentConversation(t, user)
	entered := make(chan struct{})
	release := make(chan struct{})
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(ctx context.Context, _ AgentModelRequest) (*AgentModelResponse, error) {
			close(entered)
			<-release
			return agentTextResponse("慢任务完成"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	task := e.createAgentTask(t, user, conv)
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 1, Tick: 10 * time.Millisecond, Heartbeat: 20 * time.Millisecond, Lease: 2 * time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	run.Go(ctx, "agent-worker", func(ctx context.Context) error { runErr <- wk.Run(ctx); return nil }, nil)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("等待模型进入超时")
	}
	// 领取后租约应被心跳续期（超过初始租约）。
	first, err := e.svc.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.State != TaskRunning || first.LeaseUntil == nil {
		t.Fatalf("在途任务 = %+v", first)
	}
	initialLease := *first.LeaseUntil
	deadline := time.Now().Add(3 * time.Second)
	extended := false
	for time.Now().Before(deadline) {
		cur, gerr := e.svc.GetTask(context.Background(), task.ID)
		if gerr == nil && cur.LeaseUntil != nil && cur.LeaseUntil.After(initialLease) {
			extended = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !extended {
		t.Fatalf("在途任务租约未被心跳续期（initial=%v）", initialLease)
	}
	close(release)
	waitAgentTaskState(t, e, task.ID, TaskDone, 5*time.Second)
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("worker.Run 优雅退出应返回 nil: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker.Run 未在取消后退出")
	}
}

// TestAgentWorkerGracefulShutdown：模型调用中取消 → Run 正常返回；任务保持 running、在途回合标记 failed（不误写 failed/blocked）。
func TestAgentWorkerGracefulShutdown(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("agent_wk_gs"))
	conv := e.seedAgentConversation(t, user)
	entered := make(chan struct{})
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(ctx context.Context, _ AgentModelRequest) (*AgentModelResponse, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	task := e.createAgentTask(t, user, conv)
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 1, Tick: 10 * time.Millisecond, Heartbeat: 20 * time.Millisecond, Lease: 2 * time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	run.Go(ctx, "agent-worker", func(ctx context.Context) error { runErr <- wk.Run(ctx); return nil }, nil)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("等待模型进入超时")
	}
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("worker.Run 优雅退出应返回 nil: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker.Run 未在取消后退出")
	}
	cur, err := e.svc.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != TaskRunning {
		t.Fatalf("取消后任务应保持 running（交由恢复/重新领取），实际 %s", cur.State)
	}
	if cur.Error != nil {
		t.Fatalf("取消不应写任务 error: %+v", cur.Error)
	}
	turns, _ := e.svc.ListTurns(context.Background(), task.ID)
	if len(turns) != 1 || turns[0].State != TurnFailed {
		t.Fatalf("取消后回合应标记 failed（避免遗留 streaming 阻塞重试）: %+v", turns)
	}
}

func waitAgentTaskState(t *testing.T, e *testEnv, taskID uuid.UUID, want TaskState, timeout time.Duration) *Task {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		cur, err := e.svc.GetTask(context.Background(), taskID)
		if err == nil && cur.State == want {
			return cur
		}
		time.Sleep(5 * time.Millisecond)
	}
	cur, _ := e.svc.GetTask(context.Background(), taskID)
	t.Fatalf("等待任务 %s 进入 %s 超时，当前 %+v", taskID, want, cur)
	return nil
}

// 审计 M2：Run 必须非阻塞调度——慢任务不阻塞其它任务领取/完成，也不暂停维护与后续领取。
type agentSlowGoalModel struct {
	release     chan struct{}
	slowStarted chan struct{}
	once        sync.Once
}

func (m *agentSlowGoalModel) Stream(ctx context.Context, req AgentModelRequest, _ func(string)) (*AgentModelResponse, error) {
	if len(req.Messages) > 0 && strings.Contains(agentHistoryText(req.Messages[0]), "慢任务") {
		m.once.Do(func() { close(m.slowStarted) })
		select {
		case <-m.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return agentTextResponse("完成"), nil
}

func TestAgentWorkerRunDoesNotBlockOnSlowTask(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	model := &agentSlowGoalModel{release: make(chan struct{}), slowStarted: make(chan struct{})}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	mk := func(goal string) *Task {
		u := e.seedUser(t, uniq("wk_slow_u"))
		conv := e.seedAgentConversation(t, u)
		return e.createAgentTask(t, u, conv, func(in *CreateTaskInput) {
			in.Goal = goal
			in.SessionID = uuid.Must(uuid.NewV7())
		})
	}
	slow := mk("慢任务")
	quick := mk("快任务")
	queued := mk("排队任务")

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 2, Tick: 20 * time.Millisecond, Heartbeat: time.Second, Lease: 30 * time.Second})
	runDone := make(chan error, 1)
	go func() { runDone <- wk.Run(runCtx) }()

	waitState := func(id uuid.UUID, want ...TaskState) TaskState {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := e.svc.GetTask(ctx, id)
			if err == nil {
				for _, w := range want {
					if cur.State == w {
						return cur.State
					}
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _ := e.svc.GetTask(ctx, id)
		t.Fatalf("任务 %s 未在期限内进入 %v，当前 %v", id, want, cur)
		return ""
	}
	select {
	case <-model.slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("慢任务未开始执行")
	}
	// 慢任务占一个槽位；另一槽位的快任务应完成，随后下一 tick 领取排队任务（旧实现会等慢任务结束才返回 Tick）。
	waitState(quick.ID, TaskDone)
	waitState(queued.ID, TaskRunning, TaskDone)
	curSlow, _ := e.svc.GetTask(ctx, slow.ID)
	if curSlow.State != TaskRunning {
		t.Fatalf("慢任务应仍 running: %s", curSlow.State)
	}
	close(model.release)
	waitState(slow.ID, TaskDone)
	cancel()
	select {
	case <-runDone:
	case <-time.After(8 * time.Second):
		t.Fatal("worker 未优雅退出")
	}
}

// 审计 M5：优雅退出（ctx 取消）时释放本 worker 仍持有的租约，任务保持 running 可被立即重新领取（无需等 MarkStalled/租约过期）。
func TestAgentWorkerGracefulShutdownReleasesLease(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	model := &agentSlowGoalModel{release: make(chan struct{}), slowStarted: make(chan struct{})}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	u := e.seedUser(t, uniq("wk_lease_u"))
	conv := e.seedAgentConversation(t, u)
	task := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) {
		in.Goal = "慢任务"
		in.SessionID = uuid.Must(uuid.NewV7())
	})
	runCtx, cancel := context.WithCancel(ctx)
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 2, Tick: 20 * time.Millisecond, Heartbeat: time.Second, Lease: 30 * time.Second})
	runDone := make(chan error, 1)
	go func() { runDone <- wk.Run(runCtx) }()
	select {
	case <-model.slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("慢任务未开始")
	}
	cancel()
	select {
	case <-runDone:
	case <-time.After(8 * time.Second):
		t.Fatal("worker 未优雅退出")
	}
	cur, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != TaskRunning || cur.LeaseUntil != nil {
		t.Fatalf("优雅退出后应保持 running 且释放租约: state=%s lease=%v err=%+v", cur.State, cur.LeaseUntil, cur.Error)
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10, Lease: time.Minute})
	if err != nil {
		t.Fatalf("ClaimTasks: %v", err)
	}
	found := false
	for _, tk := range claimed {
		if tk.ID == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("释放租约后应可被重新领取: %v", claimed)
	}
}
