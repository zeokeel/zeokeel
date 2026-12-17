package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type agentThinkingModel struct{ thinking, text []string }

func (m *agentThinkingModel) Stream(ctx context.Context, _ AgentModelRequest, onText func(string)) (*AgentModelResponse, error) {
	sink := AgentThinkingSinkFrom(ctx)
	for _, c := range m.thinking {
		if sink != nil {
			sink(c)
		}
	}
	full := ""
	for _, c := range m.text {
		full += c
		onText(c)
	}
	return agentTextResponse(full), nil
}

// 思考内容经 assistant_thinking_delta 外送；增量全部在 assistant_message 之前写入（ADR-325、326）。
func TestAgentRuntimeStreamsThinkingDeltas(t *testing.T) {
	e := newTestEnv(t)
	task, cat := agentRuntimeSetup(t, e, nil, &agentFakeModel{}, &agentFakeInvoker{})
	model := &agentThinkingModel{thinking: []string{"先查", "一下"}, text: []string{"结果", "如下"}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 100)
	thinking, text := "", ""
	msgSeq := int64(-1)
	var lastDelta int64
	for _, ev := range evs {
		switch ev.Type {
		case TaskEventAssistantThinkingDelta:
			thinking += mustEventPayload(t, ev)["text"].(string)
			lastDelta = ev.Seq
		case TaskEventAssistantDelta:
			text += mustEventPayload(t, ev)["text"].(string)
			lastDelta = ev.Seq
		case TaskEventAssistantMessage:
			if msgSeq < 0 {
				msgSeq = ev.Seq
			}
		}
	}
	if thinking != "先查一下" || text != "结果如下" {
		t.Fatalf("思考 = %q，正文 = %q；事件 %v", thinking, text, taskEventTypes(evs))
	}
	if msgSeq < 0 || lastDelta > msgSeq {
		t.Fatalf("增量应在 assistant_message 之前：%v", taskEventTypes(evs))
	}
	if p := mustEventPayload(t, agentEventsOfType(evs, TaskEventAssistantMessage)[0]); p["text"] != "结果如下" {
		t.Fatalf("assistant_message 不应包含思考内容：%v", p)
	}
}

type idEventSink struct {
	recEventSink
	ids []string
}

func (s *idEventSink) EmitWithID(ctx context.Context, id, event string, data json.RawMessage) error {
	s.mu.Lock()
	s.ids = append(s.ids, id)
	s.mu.Unlock()
	return s.Emit(ctx, event, data)
}

// SSE 事件带 id（= seq）；请求未给 since 时以 Last-Event-ID 续传（ADR-326）。
func TestAgentTaskEventsStreamIDAndLastEventID(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	owner := e.seedUser(t, uniq("evid_u"))
	conv := e.seedAgentConversation(t, owner)
	task := e.createAgentTask(t, owner, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "turn_started", map[string]any{"seq": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &owner); err != nil {
		t.Fatal(err)
	}
	all, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	resume := all[1].Seq
	sink := &idEventSink{}
	sctx := contract.WithLastEventID(contract.WithStreamSink(ctx, sink), fmt.Sprint(resume))
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(owner),
		Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}
	if _, err := e.svc.agentTaskEvents(sctx, call); err != nil {
		t.Fatal(err)
	}
	if len(sink.ids) != len(all)-2 {
		t.Fatalf("应从 Last-Event-ID 之后续传：收到 %d 条，共 %d 条", len(sink.ids), len(all))
	}
	for i, id := range sink.ids {
		if id != fmt.Sprint(all[i+2].Seq) {
			t.Fatalf("第 %d 条 id = %s，期望 %d", i, id, all[i+2].Seq)
		}
	}
	// 显式 since 优先于 Last-Event-ID
	sink2 := &idEventSink{}
	sctx2 := contract.WithLastEventID(contract.WithStreamSink(ctx, sink2), fmt.Sprint(resume))
	call.Args = json.RawMessage(`{"taskId":"` + task.ID.String() + `","since":0}`)
	if _, err := e.svc.agentTaskEvents(sctx2, call); err != nil {
		t.Fatal(err)
	}
	if len(sink2.ids) != len(all)-2 {
		t.Fatalf("since=0 视为缺省，仍按 Last-Event-ID：%d", len(sink2.ids))
	}
}
