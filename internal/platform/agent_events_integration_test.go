package platform

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

type recEventSink struct {
	mu     sync.Mutex
	events []struct {
		name string
		data json.RawMessage
	}
	starts  int
	started chan struct{}
}

// Start 实现 contract.StreamStarter：记录流是否在事件之前建立（审计 M1）。
func (s *recEventSink) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	if s.started != nil {
		select {
		case <-s.started:
		default:
			close(s.started)
		}
	}
	return nil
}

func (s *recEventSink) Emit(_ context.Context, event string, data json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, struct {
		name string
		data json.RawMessage
	}{event, append([]byte(nil), data...)})
	return nil
}

func (s *recEventSink) snapshot() []struct {
	name string
	data json.RawMessage
} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]struct {
		name string
		data json.RawMessage
	}(nil), s.events...)
}

// 非流式快照 / since 补齐 / 本人或管理员范围。
func TestAgentTaskEventsSnapshot(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	owner := e.seedUser(t, uniq("evt_u"))
	other := e.seedUser(t, uniq("evt_o"))
	conv := e.seedAgentConversation(t, owner)
	task := e.createAgentTask(t, owner, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "turn_started", map[string]any{"seq": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &owner); err != nil {
		t.Fatal(err)
	}
	// 本人：全部事件。
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner), Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}
	res, err := e.svc.agentTaskEvents(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	snap := res.Value.(agentEventsSnapshotOut)
	if snap.TaskID != task.ID || snap.State != TaskCancelled || len(snap.Events) != 3 || snap.LastSeq != 3 {
		t.Fatalf("快照异常: %+v events=%d", snap, len(snap.Events))
	}
	if snap.Events[0].Seq != 1 || snap.Events[1].Type != "turn_started" || snap.Events[2].Type != TaskEventStateChange {
		t.Fatalf("事件顺序/类型异常: %+v", snap.Events)
	}
	// since 补齐：只返回 seq > since。
	call.Args = json.RawMessage(`{"taskId":"` + task.ID.String() + `","since":1}`)
	res, err = e.svc.agentTaskEvents(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	snap = res.Value.(agentEventsSnapshotOut)
	if len(snap.Events) != 2 || snap.Events[0].Seq != 2 || snap.LastSeq != 3 {
		t.Fatalf("since 补齐异常: %+v", snap)
	}
	// 非本人普通用户：not_found（不泄露存在性）。
	if _, err := e.svc.agentTaskEvents(ctx, &contract.Call{CapabilityID: "platform.agent.task.events",
		Principal: principal(other), Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}); err == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("非本人应 not_found: %v", err)
	}
	// 平台管理员也不能读他人任务的事件流（含回合内容，ADR-476）：not_found。
	if _, err := e.svc.agentTaskEvents(ctx, &contract.Call{CapabilityID: "platform.agent.task.events",
		Principal: e.admin, Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}); err == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("平台管理员读他人事件流应 not_found: %v", err)
	}
	// 参数校验。
	if _, err := e.svc.agentTaskEvents(ctx, &contract.Call{CapabilityID: "platform.agent.task.events",
		Principal: principal(owner), Args: json.RawMessage(`{}`)}); err == nil || contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("缺 taskId 应 validation_failed: %v", err)
	}
}

// 流式 SSE：先补齐历史、跟随新事件、到终态后以 result 返回；follow=false 仍返回快照。
func TestAgentTaskEventsStreamFollow(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	owner := e.seedUser(t, uniq("evt_s"))
	conv := e.seedAgentConversation(t, owner)
	task := e.createAgentTask(t, owner, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	// 历史事件：seq 1（state_change）。
	sink := &recEventSink{}
	streamCtx := contract.WithStreamSink(ctx, sink)
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner), Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}
	// 后台写入新事件并终止任务。
	g, _ := run.WithContext(ctx)
	g.Go("events-writer", func(ctx context.Context) error {
		time.Sleep(120 * time.Millisecond)
		if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "turn_started", map[string]any{"seq": 1}); err != nil {
			return err
		}
		time.Sleep(120 * time.Millisecond)
		_, err := e.svc.CancelTask(ctx, task.ID, &owner)
		return err
	})
	done := make(chan struct{})
	var res *contract.Result
	var err error
	go func() {
		res, err = e.svc.agentTaskEvents(streamCtx, call)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("SSE 跟随超时")
	}
	if err != nil {
		t.Fatal(err)
	}
	out := res.Value.(agentEventsStreamOut)
	if out.TaskID != task.ID || out.State != TaskCancelled || out.LastSeq != 3 {
		t.Fatalf("流式结果异常: %+v", out)
	}
	evs := sink.snapshot()
	if len(evs) != 3 {
		t.Fatalf("应输出 3 条 task_event，实际 %d", len(evs))
	}
	var seqs []int64
	for _, ev := range evs {
		if ev.name != "task_event" {
			t.Fatalf("事件名 = %q", ev.name)
		}
		var m map[string]any
		if err := json.Unmarshal(ev.data, &m); err != nil {
			t.Fatalf("事件 data 非 JSON: %s", ev.data)
		}
		seqs = append(seqs, int64(m["seq"].(float64)))
		if m["taskId"] != task.ID.String() || m["type"] == "" {
			t.Fatalf("事件字段异常: %s", ev.data)
		}
	}
	if seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("流式事件 seq = %v，want [1 2 3]", seqs)
	}

	// follow=false 且带 sink：返回快照，不写事件。
	sink2 := &recEventSink{}
	call2 := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner),
		Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `","follow":false}`)}
	res, err = e.svc.agentTaskEvents(contract.WithStreamSink(ctx, sink2), call2)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Value.(agentEventsSnapshotOut); !ok || len(sink2.snapshot()) != 0 {
		t.Fatalf("follow=false 应返回快照且不输出事件: %T %d", res.Value, len(sink2.snapshot()))
	}
}

// 示例契约：events 快照示例。
func TestAgentTaskEventsExamplesContract(t *testing.T) {
	e := newTestEnv(t)
	e.seedAgentTaskExamples(t)
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI,
		Scopes: []string{"platform:admin"}, AuthTime: time.Now()}
	specs := e.svc.agentEventsSpecs()
	if len(specs) != 1 || specs[0].ID != "platform.agent.task.events" || specs[0].Expose.MCP || !specs[0].Expose.UI {
		t.Fatalf("事件能力定义异常: %+v", specs)
	}
	for _, sp := range specs {
		checkExamples(t, sp, p)
	}
}

// 审计 M1：follow 在已追平且暂无新事件时也必须先调用 StreamStarter.Start（写响应头+心跳），再等待事件。
func TestAgentTaskEventsFollowStartsStreamBeforeEvents(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	owner := e.seedUser(t, uniq("evt_start"))
	conv := e.seedAgentConversation(t, owner)
	task := e.createAgentTask(t, owner, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	// 等 Start 被调用后再让任务终止；期间不应有任何 task_event 被写出（已追平）。
	sink := &recEventSink{started: make(chan struct{})}
	streamCtx := contract.WithStreamSink(ctx, sink)
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner), Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `","since":1}`)}
	done := make(chan struct{})
	var res *contract.Result
	var err error
	go func() {
		res, err = e.svc.agentTaskEvents(streamCtx, call)
		close(done)
	}()
	select {
	case <-sink.started:
	case <-time.After(3 * time.Second):
		t.Fatal("follow 未在等待事件前建立流（StreamStarter.Start 未调用）")
	}
	select {
	case <-done:
		t.Fatal("任务尚未终态，follow 不应提前结束")
	case <-time.After(120 * time.Millisecond):
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &owner); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("follow 未在任务终态后结束")
	}
	if err != nil {
		t.Fatalf("follow: %v", err)
	}
	if sink.starts != 1 {
		t.Fatalf("Start 调用次数 = %d", sink.starts)
	}
	if out, ok := res.Value.(agentEventsStreamOut); !ok || out.TaskID != task.ID || out.State != TaskCancelled {
		t.Fatalf("结果 = %+v", res.Value)
	}
}

// 第 20.6.4 节（ADR-201）：SSE 跟随由 LISTEN/NOTIFY 唤醒；兜底轮询间隔远大于唤醒延迟。
// 事件写入（同事务 pg_notify zeokeel_events/agent_task_event）后订阅者应在远小于兜底间隔内收到。
func TestAgentTaskEventsFollowWakesOnNotify(t *testing.T) {
	e := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clearAgentTasks(t, e)
	owner := e.seedUser(t, uniq("evt_n"))
	conv := e.seedAgentConversation(t, owner)
	task := e.createAgentTask(t, owner, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	// 共享监听器：与 cmd/zeokeel 的接线相同（zeokeel_events → WakeAgentTaskEvents）。
	cfg, err := pgx.ParseConfig(e.env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	l := store.NewListener(cfg, store.ListenerHandler{OnNotify: func(_ context.Context, n store.Notification) {
		if n.Channel != store.ChannelEvents {
			return
		}
		if ev, derr := store.DecodeEvent(n.Payload); derr == nil && ev.Type == store.EventAgentTaskEvent {
			e.svc.WakeAgentTaskEvents(ev.Key)
		}
	}})
	g, gctx := run.WithContext(ctx)
	g.Go("listener", l.Run)
	deadline := time.Now().Add(10 * time.Second)
	for l.DisconnectedFor() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("监听连接未建立")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.svc.EnableAgentEventNotify(5 * time.Second)

	sink := &recEventSink{started: make(chan struct{})}
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner),
		Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `","since":1}`)}
	done := make(chan error, 1)
	g.Go("follow", func(context.Context) error {
		_, ferr := e.svc.agentTaskEvents(contract.WithStreamSink(gctx, sink), call)
		done <- ferr
		return nil
	})
	select {
	case <-sink.started:
	case <-time.After(3 * time.Second):
		t.Fatal("流未建立")
	}
	time.Sleep(300 * time.Millisecond) // 确保订阅者已追平并进入等待
	start := time.Now()
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "turn_started", map[string]any{"seq": 1}); err != nil {
		t.Fatal(err)
	}
	for len(sink.snapshot()) == 0 {
		if time.Since(start) > 2*time.Second {
			t.Fatalf("事件写入后 2 秒内未唤醒订阅者（兜底轮询为 5 秒）")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &owner); err != nil {
		t.Fatal(err)
	}
	select {
	case ferr := <-done:
		if ferr != nil {
			t.Fatalf("follow: %v", ferr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("任务终态后 2 秒内 follow 未结束")
	}
	cancel()
	_ = g.Wait()
}
