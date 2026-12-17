package platform

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/run"
)

// 后台调度可靠性（ADR-319）：坏数据 / 确定性错误不得拖垮整个调度器。

// rawTaskState 直接读任务状态与错误原因（损坏的任务 GetTask 会解码失败）。
func rawTaskState(t *testing.T, e *testEnv, id uuid.UUID) (state, reason string, runErrors int, retryAfter *time.Time) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state, coalesce(error->>'reason', ''), run_errors, retry_after FROM platform.agent_task WHERE id = $1`, id).
			Scan(&state, &reason, &runErrors, &retryAfter)
	})
	return
}

// TestAgentWorkerCorruptTaskDoesNotBlockClaim：一条无法解码的任务（排在最前的 queued 任务、心跳超时的 running 任务）
// 不得让维护扫描或领取整体失败；损坏任务转 failed，其他任务照常领取执行。
func TestAgentWorkerCorruptTaskDoesNotBlockClaim(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_poison_u"))
	other := e.seedUser(t, uniq("agent_poison_o"))
	conv := e.seedAgentConversation(t, user)
	conv2 := e.seedAgentConversation(t, other)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})

	bad := e.createAgentTask(t, other, conv2, func(in *CreateTaskInput) { in.Priority = 500 })
	e.exec(t, `UPDATE platform.agent_task SET allowed_caps = '{"x":1}'::jsonb WHERE id = $1`, bad.ID)

	stale := e.createAgentTask(t, other, conv2)
	lease := now.Add(10 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: stale.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.agent_task SET heartbeat_at = $2, allowed_caps = '"bad"'::jsonb WHERE id = $1`, stale.ID, now.Add(-3*time.Minute))

	good := e.createAgentTask(t, user, conv)
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 2, Tick: 10 * time.Millisecond, Heartbeat: 20 * time.Millisecond, Lease: 2 * time.Second})
	res, err := wk.Tick(ctx)
	if err != nil {
		t.Fatalf("坏数据不应让 Tick 失败: %v", err)
	}
	if res.Claimed != 1 || res.Processed != 1 {
		t.Fatalf("Tick 统计 = %+v，应领取并执行正常任务", res)
	}
	cur, err := e.svc.GetTask(ctx, good.ID)
	if err != nil || cur.State != TaskDone {
		t.Fatalf("正常任务 = %+v err=%v", cur, err)
	}
	for _, id := range []uuid.UUID{bad.ID, stale.ID} {
		if st, reason, _, _ := rawTaskState(t, e, id); st != string(TaskFailed) || reason != ReasonInternalError {
			t.Fatalf("损坏任务 %s 状态 = %s/%s，want failed/%s", id, st, reason, ReasonInternalError)
		}
	}
}

// TestAgentWorkerRunErrorBackoff：执行在模型调用之前就确定性出错的任务，不得每个 tick 被重新领取；
// 按退避重试，连续出错达到上限转 failed（error.reason = internal_error）。
func TestAgentWorkerRunErrorBackoff(t *testing.T) {
	now := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_backoff_u"))
	conv := e.seedAgentConversation(t, user)
	model := &agentFakeModel{}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	task := e.createAgentTask(t, user, conv)
	// used.skills 不是数组：每次执行都在调模型之前出错（确定性错误）。
	e.exec(t, `UPDATE platform.agent_task SET used = '{"skills":"bad"}'::jsonb WHERE id = $1`, task.ID)

	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 1, Tick: 10 * time.Millisecond, Heartbeat: 50 * time.Millisecond, Lease: time.Minute})
	res, err := wk.Tick(ctx)
	if err != nil || res.Claimed != 1 || res.Failed != 1 {
		t.Fatalf("第一次 Tick = %+v err=%v", res, err)
	}
	st, _, n, retry := rawTaskState(t, e, task.ID)
	if st != string(TaskRunning) || n != 1 || retry == nil || !retry.After(now) {
		t.Fatalf("第一次出错后 state=%s run_errors=%d retry_after=%v", st, n, retry)
	}
	// 退避期内不再领取。
	if res, err := wk.Tick(ctx); err != nil || res.Claimed != 0 {
		t.Fatalf("退避期内 Tick = %+v err=%v", res, err)
	}
	for i := 2; i <= agentMaxRunErrors; i++ {
		now = now.Add(agentRunErrorBackoffMax + time.Second)
		if res, err := wk.Tick(ctx); err != nil || res.Claimed != 1 {
			t.Fatalf("第 %d 次 Tick = %+v err=%v", i, res, err)
		}
	}
	st, reason, _, _ := rawTaskState(t, e, task.ID)
	if st != string(TaskFailed) || reason != ReasonInternalError {
		t.Fatalf("连续出错 %d 次后 = %s/%s，want failed/%s", agentMaxRunErrors, st, reason, ReasonInternalError)
	}
	if model.callCount() != 0 {
		t.Fatalf("不应调用模型，实际 %d 次", model.callCount())
	}
	// 正常执行后清零：另建一个任务先出错一次，再修好数据后执行成功。
	t2 := e.createAgentTask(t, user, conv)
	e.exec(t, `UPDATE platform.agent_task SET used = '{"skills":"bad"}'::jsonb WHERE id = $1`, t2.ID)
	if _, err := wk.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.agent_task SET used = '{}'::jsonb WHERE id = $1`, t2.ID)
	now = now.Add(agentRunErrorBackoffMax + time.Second)
	if res, err := wk.Tick(ctx); err != nil || res.Processed != 1 {
		t.Fatalf("修复后 Tick = %+v err=%v", res, err)
	}
	if st, _, n, retry := rawTaskState(t, e, t2.ID); st != string(TaskDone) || n != 0 || retry != nil {
		t.Fatalf("成功后 state=%s run_errors=%d retry_after=%v", st, n, retry)
	}
}

// TestAgentWorkerCancelStopsInflightPromptly：取消任务后，worker 收到任务事件唤醒即停止在途模型调用，
// 不必等下一次心跳（审计 6.2-3）；并发槽位在 RunTask 真正返回后才归还。
func TestAgentWorkerCancelStopsInflightPromptly(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_cancel_u"))
	conv := e.seedAgentConversation(t, user)
	started := make(chan struct{})
	stopped := make(chan time.Time, 1)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(c context.Context, _ AgentModelRequest) (*AgentModelResponse, error) {
			close(started)
			<-c.Done()
			stopped <- time.Now()
			return nil, c.Err()
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	task := e.createAgentTask(t, user, conv)
	// 心跳间隔很长：只有任务事件唤醒能及时发现取消。
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 1, Tick: 10 * time.Millisecond, Heartbeat: time.Minute, Lease: 3 * time.Minute})
	tickDone := make(chan struct{})
	run.Go(ctx, "test-tick", func(c context.Context) error {
		defer close(tickDone)
		_, _ = wk.Tick(c)
		return nil
	}, nil)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("模型调用未开始")
	}
	cancelAt := time.Now()
	if _, err := e.svc.CancelTask(ctx, task.ID, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-stopped:
		if d := at.Sub(cancelAt); d > 3*time.Second {
			t.Fatalf("取消后 %s 才停止模型调用", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消后在途模型调用没有停止")
	}
	select {
	case <-tickDone:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 Tick 未返回")
	}
}

// TestAgentCancelShellOnlyAfterCommit：取消事务回滚时不得先杀掉正在执行的 bash（审计 6.2-8）。
func TestAgentCancelShellOnlyAfterCommit(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_cancel_sh"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	killed := false
	registerAgentShellExec(task.ID, func() { killed = true })
	defer unregisterAgentShellExec(task.ID, nil)
	errRollback := errors.New("回滚")
	err := e.svc.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tk, err := e.svc.loadTaskTx(ctx, tx, task.ID, true)
		if err != nil {
			return err
		}
		if _, err := e.svc.cancelTaskTx(ctx, tx, tk, nil); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("err = %v", err)
	}
	if killed {
		t.Fatal("取消事务回滚了，命令却已被杀掉")
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !killed {
		t.Fatal("取消提交后应停止正在执行的命令")
	}
}
