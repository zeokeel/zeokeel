// Port of DSH packages/core/agent-loop/tests/contract-regressions.spec.ts
// (finish-error translation, boundary recovery, containment, call identity).

package agentloop

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func finishErrorResponse(failure *llm.LlmFailure) []llm.StreamChunk {
	return []llm.StreamChunk{llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: failure}, nil)}
}

func turnEndReasons(t *testing.T, s *session.Session) []session.TurnEndReason {
	t.Helper()
	var reasons []session.TurnEndReason
	for _, event := range eventsOf(s, session.EventTurnEnd) {
		reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
	}
	return reasons
}

type boundaryCounts struct {
	turnStart, turnEnd, stepStart, stepEnd, errors int
}

func countBoundaries(t *testing.T, s *session.Session) boundaryCounts {
	t.Helper()
	var counts boundaryCounts
	for _, event := range s.Events() {
		switch event.Type {
		case session.EventTurnStart:
			counts.turnStart++
		case session.EventTurnEnd:
			counts.turnEnd++
			if decode[session.TurnEndData](t, event).Reason.Kind == session.TurnEndError {
				counts.errors++
			}
		case session.EventStepStart:
			counts.stepStart++
		case session.EventStepEnd:
			counts.stepEnd++
		}
	}
	return counts
}

func TestContractFinishErrorEndsTheTurnAsError(t *testing.T) {
	failure := &llm.LlmFailure{Message: "provider 401", Code: "AUTH"}
	h := newHarness(t, newMockAdapter(chunksEntry(finishErrorResponse(failure))), nil)
	a := h.create(t, "a-finish-error", nil)
	var mu sync.Mutex
	var errorTurns []int
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		errorTurns = append(errorTurns, p.Turn)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 1 || reasons[0].Kind != session.TurnEndError || reasons[0].Error == nil ||
		reasons[0].Error.Message != "provider 401" || reasons[0].Error.Code != "AUTH" {
		t.Fatalf("reasons = %+v", reasons)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(errorTurns, []int{1}) {
		t.Fatalf("error turns = %v", errorTurns)
	}
	if len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 {
		t.Fatal("a failed step must not synthesize an assistant message")
	}
}

func TestContractFinishAbortedEndsTheTurnAsError(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(finishErrorResponse(&llm.LlmFailure{Message: "model stream aborted", Code: "ABORTED"}))), nil)
	a := h.create(t, "a-finish-aborted", nil)
	send(t, a, "go")
	waitIdle(t, a)
	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 1 || reasons[0].Kind != session.TurnEndError || reasons[0].Error == nil || reasons[0].Error.Code != "ABORTED" {
		t.Fatalf("reasons = %+v", reasons)
	}
	if len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 {
		t.Fatal("an aborted step must not synthesize an assistant message")
	}
}

func TestContractFinishErrorWithoutACode(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(finishErrorResponse(&llm.LlmFailure{Message: "codeless failure", Code: "UNKNOWN"}))), nil)
	a := h.create(t, "a-finish-error-nocode", nil)
	send(t, a, "go")
	waitIdle(t, a)
	reasons := turnEndReasons(t, a.Session())
	if len(reasons) != 1 || reasons[0].Error == nil || reasons[0].Error.Message != "codeless failure" || reasons[0].Error.Code != "UNKNOWN" {
		t.Fatalf("reasons = %+v", reasons)
	}
}

func TestContractStepStartIsCommittedBeforeItsListenerFires(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("done"))), nil)
	a := h.create(t, "a-step-order", nil)
	var mu sync.Mutex
	var observed []string
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject != a.Session() || event.Type != session.EventStepStart {
			return
		}
		events := subject.Events()
		mu.Lock()
		observed = append(observed, events[len(events)-1].Type)
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(observed, []string{session.EventStepStart}) {
		t.Fatalf("observed = %v", observed)
	}
}

func TestContractAThrowingStepStartObserverCannotChangeTheTurn(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("request completed"))), nil)
	a := h.create(t, "a-stepstart", nil)
	threw := false
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventStepStart && !threw {
			threw = true
			panic("boom step-start")
		}
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var failures []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		failures = append(failures, p.Error.Error())
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	counts := countBoundaries(t, a.Session())
	if counts.turnStart != 1 || counts.turnEnd != 1 || counts.stepStart != 1 || counts.stepEnd != 1 || counts.errors != 0 {
		t.Fatalf("counts = %+v", counts)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(failures) != 0 {
		t.Fatalf("agent/error = %v", failures)
	}
	types := eventTypes(a.Session())
	if slices.Index(types, session.EventStepEnd) > slices.Index(types, session.EventTurnEnd) {
		t.Fatalf("step/end must precede turn/end: %v", types)
	}
}

func TestContractATurnStartVetoLeavesNoDurableTurnState(t *testing.T) {
	adapter := newMockAdapter()
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-turnstart-veto", nil)
	rejected := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventTurnStart && !rejected {
			rejected = true
			return errString("reject turn-start before commit")
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
	var messages []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		messages = append(messages, p.Error.Error())
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "rejected")
	waitIdle(t, a)
	if len(adapter.Requests()) != 0 {
		t.Fatalf("requests = %d", len(adapter.Requests()))
	}
	if slices.Contains(eventTypes(a.Session()), session.EventTurnStart) || slices.Contains(eventTypes(a.Session()), session.EventUserMessage) {
		t.Fatalf("a rejected turn start must leave no events: %v", eventTypes(a.Session()))
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(messages, []string{"reject turn-start before commit"}) {
		t.Fatalf("agent/error = %v", messages)
	}
}

func TestContractAStepStartVetoDoesNotInventAStepBoundary(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("never reached")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-stepstart-veto", nil)
	rejected := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventStepStart && !rejected {
			rejected = true
			return errString("reject step-start before commit")
		}
		return nil
	})
	defer remove()
	send(t, a, "go")
	waitIdle(t, a)
	if len(adapter.Requests()) != 0 {
		t.Fatalf("requests = %d", len(adapter.Requests()))
	}
	counts := countBoundaries(t, a.Session())
	if counts.turnStart != 1 || counts.turnEnd != 1 || counts.stepStart != 0 || counts.stepEnd != 0 || counts.errors != 1 {
		t.Fatalf("counts = %+v", counts)
	}
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Error == nil || !strings.Contains(reason.Error.Message, "reject step-start before commit") {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestContractAStepEndVetoEndsTheTurnWithThatError(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("completed before close validation")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-stepend-veto", nil)
	rejected := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventStepEnd && !rejected {
			rejected = true
			return errString("reject first step-end")
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
	var messages []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		messages = append(messages, p.Error.Error())
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if len(adapter.Requests()) != 1 {
		t.Fatalf("requests = %d", len(adapter.Requests()))
	}
	mu.Lock()
	got := slices.Clone(messages)
	mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "reject first step-end") {
		t.Fatalf("agent/error = %v", got)
	}
	counts := countBoundaries(t, a.Session())
	if counts.turnStart != 1 || counts.turnEnd != 1 || counts.stepStart != 1 || counts.stepEnd != 0 || counts.errors != 1 {
		t.Fatalf("counts = %+v", counts)
	}
}

func TestContractAThrowingErrorListenerKeepsTheTurnBalanced(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(finishErrorResponse(&llm.LlmFailure{Message: "provider 500", Code: "SERVER"})),
		chunksEntry(textResponse("turn 2 ok")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-errorlistener", nil)
	threw := false
	if _, err := coreagent.OnError(h.root, func(coreagent.ErrorPayload) error {
		if !threw {
			threw = true
			panic("boom error-listener")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	counts := countBoundaries(t, a.Session())
	if counts.turnStart != 1 || counts.turnEnd != 1 || counts.stepStart != counts.stepEnd || counts.errors != 1 {
		t.Fatalf("counts = %+v", counts)
	}
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Error == nil || reason.Error.Code != "SERVER" {
		t.Fatalf("reason = %+v", reason)
	}
	if !threw {
		t.Fatal("the throwing listener must have run")
	}
	send(t, a, "again")
	waitIdle(t, a)
	counts = countBoundaries(t, a.Session())
	if counts.turnStart != 2 || counts.turnEnd != 2 || counts.stepStart != counts.stepEnd {
		t.Fatalf("counts after the second turn = %+v", counts)
	}
}

func TestContractDisposalDuringATurnEndsItAbortedDisposed(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-dispose", nil)
	var mu sync.Mutex
	var reasons []session.TurnEndReason
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnEnd {
			mu.Lock()
			reasons = append(reasons, decode[session.TurnEndData](t, event).Reason)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	<-adapter.streaming
	if err := h.loop.ctx.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	counts := countBoundaries(t, a.Session())
	if counts.turnStart != 1 || counts.turnEnd != 1 || counts.errors != 0 {
		t.Fatalf("counts = %+v", counts)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 1 || reasons[0].Kind != session.TurnEndAborted || reasons[0].Reason == nil || reasons[0].Reason.Kind != "disposed" {
		t.Fatalf("reasons = %+v", reasons)
	}
}

func TestContractSteerFromTurnStoppingContinuesTheTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("no tools, would stop here")), chunksEntry(textResponse("continued because of steering")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	steered := false
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, payload coreagent.TurnStoppingPayload) error {
		if steered {
			return nil
		}
		steered = true
		return payload.Agent.Steer(userMessage("one more thing"))
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	joined := strings.Join(encodedMessages(t, requests[1].Messages), "\n")
	if !strings.Contains(joined, "one more thing") {
		t.Fatalf("the steered message must reach the next step: %s", joined)
	}
}

func TestContractAThrowingTurnStoppingListenerEndsTheTurnWithAnError(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	threw := false
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, _ coreagent.TurnStoppingPayload) error {
		if !threw {
			threw = true
			return errString("broken continuation plugin")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || reason.Error == nil || !strings.Contains(reason.Error.Message, "broken continuation plugin") {
		t.Fatalf("reason = %+v", reason)
	}
	send(t, a, "second")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", a.Status())
	}
}

func TestContractToolResultKeepsTheModelCallIdentity(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"x": 1}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "echo", Description: "echo",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("x", tools.ValueSchemaSpec{Type: "number"})},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) { return "ok", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seenCallID := ""
	disposer, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		mu.Lock()
		seenCallID = string(exec.CallID)
		mu.Unlock()
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock("ok")}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	a := h.create(t, "a-callid", nil)
	send(t, a, "use tool")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if seenCallID != "c1" {
		t.Fatalf("post-execute callId = %q", seenCallID)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("tool/result = %d", len(results))
	}
	data := decode[session.ToolResultData](t, results[0])
	if data.Message.ToolCallID != "c1" || data.Message.Source.CallID != "c1" {
		t.Fatalf("message identity = %+v", data.Message)
	}
}

func TestContractDuplicateAdapterRegistrationIsRejected(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	second := newMockAdapter()
	if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, second); err == nil {
		t.Fatal("a duplicate adapter registration must be rejected")
	}
}

// errString is a plain sentinel error for veto/refusal paths.
type errString string

func (e errString) Error() string { return string(e) }
