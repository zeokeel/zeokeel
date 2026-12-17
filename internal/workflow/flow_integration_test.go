package workflow

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

func flowSpec(app, on, do string) string {
	s := `{"document": {"dsl": "1.1.0", "namespace": "` + app + `", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"}`
	if on != "" {
		s += `, "schedule": {"on": {"one": {"with": ` + on + `}}}`
	}
	return s + `, "do": ` + do + `}`
}

const prefix = "com.example.paas"

func TestEventTriggersWorkflowEndToEnd(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("won", "flw_won", flowSpec(te.app,
		`{"type": "`+prefix+`.record.transitioned", "data": {"transition": "win"}}`,
		`[{"c": {"call": "zeokeel", "with": {"capability": "`+te.app+`.contract.create", "args": {"opp": "${ event.data.record.id }", "n": "${ input.record.name }"}}}}]`)))
	te.caps[te.app+".contract.create"] = [2]bool{false, true}
	ev := te.emit(t, prefix+".record.transitioned", te.app+"/opportunity", map[string]any{"transition": "win", "record": map[string]any{"id": "r9", "name": "大单"}})
	te.emit(t, prefix+".record.transitioned", te.app+"/opportunity", map[string]any{"transition": "lose", "record": map[string]any{"id": "r8"}})
	te.runJobs(t, 10)
	calls := te.inv.Calls()
	if len(calls) != 1 {
		t.Fatalf("应调用 1 次能力，得到 %d", len(calls))
	}
	c := calls[0]
	if c.Cap != te.app+".contract.create" || c.Args["opp"] != "r9" || c.Args["n"] != "大单" || c.Args["idempotency_key"] == nil {
		t.Fatalf("call %+v", c)
	}
	if c.P.Channel != contract.ChannelWorkflow || c.P.App != te.app || c.P.ClientID != "workflow:flw_won" || !c.P.IsSystem() {
		t.Fatalf("principal %+v", c.P)
	}
	if contract.ChainDepth(c.Ctx) != 1 {
		t.Fatalf("流程发起的调用链深度应为 1，得到 %d", contract.ChainDepth(c.Ctx))
	}
	insts := te.instances(t)
	if len(insts) != 1 || insts[0].Status != FlowCompleted || *insts[0].TriggerKey == "" {
		t.Fatalf("%+v", insts)
	}
	if want := ev.ID + ":flw_won"; *insts[0].TriggerKey != want {
		t.Fatalf("trigger_key %s want %s", *insts[0].TriggerKey, want)
	}
	if st := te.steps(t, insts[0].ID); len(st) != 1 || st[0] != "1 /do/0/c succeeded" {
		t.Fatalf("steps %v", st)
	}
	for _, j := range te.jobs(t, KindWorkflowStep) {
		if j.Status != queue.StatusSucceeded {
			t.Fatalf("step job %+v", j)
		}
	}
}

func TestDispatchExactlyOnceAndReplay(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)),
		wfResource("b", "flw_b", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"b": 1}}}]`)))
	ev := te.emit(t, "x.y", te.app+"/o", map[string]any{})
	ctx := context.Background()
	// 两个实例并发分发：advisory lock 保证同一批只被一个事务处理
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			if _, err := te.e.DispatchApp(ctx, te.app); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, _ := te.e.DispatchApp(ctx, te.app); n != 0 {
		t.Fatalf("已分发的事件不应再次分发: %d", n)
	}
	triggers := te.jobs(t, KindWorkflowTrigger)
	if len(triggers) != 2 {
		t.Fatalf("每个订阅者一个任务，得到 %d", len(triggers))
	}
	keys := map[string]bool{triggers[0].UniqueKey: true, triggers[1].UniqueKey: true}
	if !keys[ev.ID+":workflow.trigger:flw_a"] || !keys[ev.ID+":workflow.trigger:flw_b"] {
		t.Fatalf("unique_key %v", keys)
	}
	// 崩溃重放：事件被重新分发（dispatched_at 回滚）时不产生重复任务
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE `+te.names.SysSchema+`.outbox SET dispatched_at = NULL`)
		return err
	})
	if n, err := te.e.DispatchApp(ctx, te.app); err != nil || n != 1 {
		t.Fatalf("重放分发 %d %v", n, err)
	}
	if got := len(te.jobs(t, KindWorkflowTrigger)); got != 2 {
		t.Fatalf("重放产生了重复任务: %d", got)
	}
	// 触发任务重放：同一 trigger_key 只创建一个实例
	te.runJobs(t, 10)
	trig := triggers[0]
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued', run_at = now() WHERE id = $1`, trig.ID)
		return err
	})
	te.runJobs(t, 10)
	insts := te.instances(t)
	if len(insts) != 2 {
		t.Fatalf("触发任务重放不应创建新实例: %d", len(insts))
	}
	for _, in := range insts {
		if in.Status != FlowCompleted {
			t.Fatalf("%+v", in)
		}
	}
}

func TestDispatchAfterCrashedTransactionReplays(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	// 分发事务中途失败：任务与 dispatched_at 一起回滚
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := te.e.DispatchApp(ctx, te.app); err == nil {
		t.Fatal("取消的上下文应使分发失败")
	}
	if got := len(te.jobs(t, KindWorkflowTrigger)); got != 0 {
		t.Fatalf("失败的分发不应留下任务: %d", got)
	}
	if n, err := te.e.DispatchApp(context.Background(), te.app); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if got := len(te.jobs(t, KindWorkflowTrigger)); got != 1 {
		t.Fatalf("got %d", got)
	}
}

func TestChainDepthLimit(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	ev, _ := NewEvent(te.env.DeploymentID, te.app, "x.y", te.app+"/o", map[string]any{}, time.Now())
	ev.Depth = contract.MaxChainDepth
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error { return WriteOutbox(ctx, tx, te.app, ev) })
	te.runJobs(t, 5)
	if got := len(te.jobs(t, KindWorkflowTrigger)); got != 0 {
		t.Fatalf("超过链深度的事件不应触发流程: %d", got)
	}
}

func TestWaitRequeuesSameJobAndResumes(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`,
		`[{"w": {"wait": {"milliseconds": 300}}}, {"c": {"call": "zeokeel", "with": {"capability": "`+te.app+`.x.get", "args": {}}}}]`)))
	te.caps[te.app+".x.get"] = [2]bool{true, false}
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	insts := te.instances(t)
	if len(insts) != 1 || insts[0].Status != FlowWaiting || insts[0].WaitingFor["until"] == nil {
		t.Fatalf("%+v", insts)
	}
	steps := te.jobs(t, KindWorkflowStep)
	if len(steps) != 1 || steps[0].Status != queue.StatusQueued || steps[0].UniqueKey != insts[0].ID.String()+":2" {
		t.Fatalf("续推进应改回同一任务行: %+v", steps)
	}
	time.Sleep(400 * time.Millisecond)
	te.runJobs(t, 10)
	insts = te.instances(t)
	if insts[0].Status != FlowCompleted {
		t.Fatalf("%+v", insts[0])
	}
	if calls := te.inv.Calls(); len(calls) != 1 || calls[0].Args["idempotency_key"] != nil {
		t.Fatalf("query 能力调用不带幂等键: %+v", calls)
	}
	if got := len(te.jobs(t, KindWorkflowStep)); got != 1 {
		t.Fatalf("不应插入新任务: %d", got)
	}
}

func TestListenResumedByEventOnce(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "start"}`,
		`[{"l": {"listen": {"to": {"one": {"with": {"type": "done", "data": {"ok": true}}}}}}}, {"s": {"set": {"got": "${ output[0].data.n }"}}}]`)))
	te.emit(t, "start", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	insts := te.instances(t)
	if insts[0].Status != FlowWaiting {
		t.Fatalf("%+v", insts[0])
	}
	te.emit(t, "done", te.app+"/o", map[string]any{"ok": false})
	te.runJobs(t, 10)
	if te.instances(t)[0].Status != FlowWaiting {
		t.Fatal("不匹配的事件不应推进")
	}
	te.emit(t, "done", te.app+"/o", map[string]any{"ok": true, "n": 7})
	te.emit(t, "done", te.app+"/o", map[string]any{"ok": true, "n": 8})
	te.runJobs(t, 10)
	in := te.instances(t)[0]
	if in.Status != FlowCompleted {
		t.Fatalf("%+v", in)
	}
	st := te.steps(t, in.ID)
	if len(st) != 2 {
		t.Fatalf("listen 只应被推进一次: %v", st)
	}
	var c map[string]any
	json.Unmarshal(in.State, &c)
	out := c["output"].(map[string]any)
	if out["got"] != 7.0 {
		t.Fatalf("应以第一个匹配事件推进: %+v", out)
	}
}

func TestListenTimeout(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "start"}`,
		`[{"l": {"listen": {"to": {"one": {"with": {"type": "done"}}}}, "timeout": {"after": {"milliseconds": 200}}}}]`)))
	te.emit(t, "start", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	if te.instances(t)[0].Status != FlowWaiting {
		t.Fatal("应等待")
	}
	time.Sleep(300 * time.Millisecond)
	te.runJobs(t, 10)
	in := te.instances(t)[0]
	if in.Status != FlowFaulted {
		t.Fatalf("超时应 faulted: %+v", in)
	}
}

func TestStaleStepJobIsNoop(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"s": {"set": {"a": 1}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	in := te.instances(t)[0]
	// 旧序号的推进任务直接成功结束，不做任何修改
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return enqueueStep(ctx, tx, te.app, in.ID, 1, nil, "", time.Time{})
	})
	te.runJobs(t, 5)
	if st := te.steps(t, in.ID); len(st) != 1 {
		t.Fatalf("%v", st)
	}
}

func TestCronTriggerCreatesInstanceOnce(t *testing.T) {
	te := newTestEnv(t)
	spec := `{"document": {"dsl": "1.1.0", "namespace": "` + te.app + `", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"},
	  "schedule": {"cron": "0 9 * * *"}, "do": [{"s": {"set": {"at": "${ input.scheduledAt }", "t": "${ event.type }"}}}]}`
	te.publish(t, 1, wfResource("daily", "flw_d", spec))
	at := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	p, _ := json.Marshal(triggerPayload{App: te.app, WorkflowID: "flw_d", ScheduledAt: &at})
	for i := 0; i < 2; i++ {
		j := &queue.Job{ID: uuid.New(), Kind: KindWorkflowTrigger, Payload: p}
		if _, err := te.e.handleTrigger(context.Background(), j); err != nil {
			t.Fatal(err)
		}
	}
	te.runJobs(t, 5)
	insts := te.instances(t)
	if len(insts) != 1 || *insts[0].TriggerKey != "cron:flw_d:2026-12-10T01:00:00Z" || insts[0].Status != FlowCompleted {
		t.Fatalf("%+v", insts)
	}
}

func TestRunSyncIdempotent(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1,
		wfResource("calc", "flw_c", flowSpec(te.app, "", `[{"c": {"call": "zeokeel", "with": {"capability": "`+te.app+`.x.update", "args": {"v": "${ input.v }"}}}}, {"s": {"set": {"r": "${ input.v * 2.0 }"}}}]`)),
		wfResource("waits", "flw_w", flowSpec(te.app, "", `[{"w": {"wait": {"seconds": 1}}}]`)))
	te.caps[te.app+".x.update"] = [2]bool{false, true}
	caller := &contract.Principal{UserID: uuid.New(), ClientID: "web-console", Channel: contract.ChannelUI}
	ctx := context.Background()
	out, err := te.e.RunSync(ctx, SyncRequest{App: te.app, WorkflowName: "calc", Input: map[string]any{"v": 2.0}, Caller: caller, OuterCallID: "outer-1"})
	if err != nil || out.(map[string]any)["r"] != 4.0 {
		t.Fatalf("%v %v", out, err)
	}
	calls := te.inv.Calls()
	if len(calls) != 1 || calls[0].P.UserID != caller.UserID || calls[0].P.Channel != contract.ChannelWorkflow {
		t.Fatalf("应以调用者身份、ChannelWorkflow 调用: %+v", calls)
	}
	wantKey := IdempotencyKey(SyncInstanceID("outer-1"), "/do/0/c", "", 1)
	if calls[0].Args["idempotency_key"] != wantKey {
		t.Fatal("内部幂等键应由 UUIDv5(外层调用 ID) 派生")
	}
	out2, err := te.e.RunSync(ctx, SyncRequest{App: te.app, WorkflowName: "calc", Input: map[string]any{"v": 2.0}, Caller: caller, OuterCallID: "outer-1"})
	if err != nil || out2.(map[string]any)["r"] != 4.0 || len(te.inv.Calls()) != 1 {
		t.Fatalf("重放应直接返回保存的输出: %v %v", out2, err)
	}
	if _, err := te.e.RunSync(ctx, SyncRequest{App: te.app, WorkflowName: "waits", Caller: caller, OuterCallID: "o2"}); err == nil {
		t.Fatal("含 wait 的流程不能同步执行")
	}
	// 失败映射为调用错误
	te.inv.respond = func(invokedCall) (*contract.Result, error) { return nil, contract.Errorf(contract.CodeForbidden, "no") }
	_, err = te.e.RunSync(ctx, SyncRequest{App: te.app, WorkflowName: "calc", Input: map[string]any{"v": 1.0}, Caller: caller, OuterCallID: "o3"})
	if contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}

func TestRunSyncTimeout(t *testing.T) {
	te := newTestEnv(t)
	te.publish(t, 1, wfResource("slow", "flw_s", flowSpec(te.app, "", `[{"c": {"call": "zeokeel", "with": {"capability": "`+te.app+`.x.get", "args": {}}}}]`)))
	te.inv.respond = func(c invokedCall) (*contract.Result, error) {
		<-c.Ctx.Done()
		return nil, contract.Errorf(contract.CodeUnavailable, "cancelled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := te.e.RunSync(ctx, SyncRequest{App: te.app, WorkflowName: "slow", Caller: &contract.Principal{UserID: uuid.New()}, OuterCallID: "t1"})
	if contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("%v", err)
	}
	if in := te.instances(t); len(in) != 1 || in[0].Status != FlowFaulted {
		t.Fatalf("超时实例应 faulted: %+v", in)
	}
}
