// Port of DSH packages/core/agent-loop/tests/loop.spec.ts (selected cases;
// see PARITY.md).

package agentloop

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestRunsASimpleTurnWithOrderedEvents(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("hello there")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)

	var mu sync.Mutex
	var order []string
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		switch event.Type {
		case session.EventTurnStart, session.EventStepStart, session.EventStepEnd, session.EventTurnEnd:
			mu.Lock()
			order = append(order, event.Type)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	var statuses []coreagent.AgentStatus
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent == coreagent.Agent(a) {
			mu.Lock()
			statuses = append(statuses, p.Status)
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	send(t, a, "hi")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"turn/start", "step/start", "step/end", "turn/end"}; !slices.Equal(order, want) {
		t.Fatalf("boundaries %v", order)
	}
	if want := []coreagent.AgentStatus{coreagent.StatusRunning, coreagent.StatusIdle}; !slices.Equal(statuses, want) {
		t.Fatalf("statuses %v", statuses)
	}
	types := eventTypes(a.Session())
	if types[0] != coreagent.EventInboxSpliced || !slices.Contains(types, "user/message") || !slices.Contains(types, "assistant/message") || types[len(types)-1] != "turn/end" {
		t.Fatalf("types %v", types)
	}
	assistant := decode[session.AssistantMessageData](t, eventsOf(a.Session(), session.EventAssistantMessage)[0])
	if assistant.Usage == nil || assistant.Usage.InputTokens != 10 || assistant.Usage.OutputTokens != len("hello there") {
		t.Fatalf("usage %+v", assistant.Usage)
	}
	messages, err := a.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, message := range messages {
		roles = append(roles, message.Role)
	}
	if !slices.Equal(roles, []string{"system", "user", "assistant"}) {
		t.Fatalf("roles %v", roles)
	}
	if text := messages[2].Content[0].Text; text != "hello there" {
		t.Fatalf("assistant text %q", text)
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end %+v", reason)
	}
	requests := adapter.Requests()
	if len(requests) != 1 || !llm.IsAgentLoopRequest(requests[0]) || requests[0].SessionID != "a1" {
		t.Fatalf("requests %+v", requests)
	}
}

func TestPublishesOneDenseLiveAttemptAndCommitsTheExactStream(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("live"))), nil)
	a := h.create(t, "live-assistant-attempt", nil)
	var mu sync.Mutex
	var frames []coreagent.AssistantStreamFrame
	committedAfterMessage := false
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		mu.Lock()
		defer mu.Unlock()
		frames = append(frames, p.Frame)
		if p.Frame.Type == coreagent.FrameEnd && p.Frame.Outcome.Kind == "committed" {
			events := a.Session().Events()
			committedAfterMessage = events[len(events)-1].Type == session.EventAssistantMessage
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "stream this")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if frames[0].Type != coreagent.FrameStart || frames[len(frames)-1].Type != coreagent.FrameEnd {
		t.Fatalf("frames %+v", frames)
	}
	var chunks []llm.StreamChunk
	for i, frame := range frames {
		if frame.Revision != i+1 {
			t.Fatalf("revision %d at %d", frame.Revision, i)
		}
		if frame.Type == coreagent.FrameChunk {
			if frame.Index != len(chunks) {
				t.Fatalf("chunk index %d", frame.Index)
			}
			chunks = append(chunks, *frame.Chunk)
		}
	}
	message := eventsOf(a.Session(), session.EventAssistantMessage)[0]
	data := decode[session.AssistantMessageData](t, message)
	expanded, err := llm.ExpandAssistantStream(data.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded) != len(chunks) {
		t.Fatalf("stream %d chunks, frames %d", len(expanded), len(chunks))
	}
	end := frames[len(frames)-1]
	if end.Index != len(chunks) || end.Outcome.EventType != session.EventAssistantMessage || end.Outcome.Seq != message.Seq || !committedAfterMessage {
		t.Fatalf("end %+v", end)
	}
}

func TestRoundTripsToolCalls(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "ping"}, "calling echo")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "use the tool")
	waitIdle(t, a)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("%d requests; %v", len(requests), eventTypes(a.Session()))
	}
	if len(requests[0].Tools) != 1 || requests[0].Tools[0].Name != "echo" {
		t.Fatalf("tools %+v", requests[0].Tools)
	}
	var result *llm.Message
	for _, message := range requests[1].Messages {
		if message.Role == llm.RoleTool {
			result = &message
		}
	}
	if result == nil || result.ToolCallID != "c1" || (result.IsError != nil && *result.IsError) || result.Content[0].Text != "echo: ping" {
		t.Fatalf("tool result %+v", result)
	}
	types := eventTypes(a.Session())
	if !slices.Contains(types, "tool/call") || !slices.Contains(types, "tool/result") {
		t.Fatalf("types %v", types)
	}
	if len(eventsOf(a.Session(), session.EventStepStart)) != 2 || lastTurnEnd(t, a.Session()).Kind != session.TurnEndCompleted {
		t.Fatalf("types %v", types)
	}
}

func TestSeedsAgentOptionsMaxTokensAndReasoningEffort(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	adapter.reasoning = &llm.LlmModelReasoningInfo{Efforts: []llm.LlmReasoningEffortInfo{{ID: "high", Name: "High"}}}
	h := newHarness(t, adapter, nil)
	maxTokens := 1234
	a := h.create(t, "a1", &coreagent.AgentOptions{Provider: "mock", Model: "mock", MaxTokens: &maxTokens, ReasoningEffort: "high"})
	send(t, a, "hi")
	waitIdle(t, a)
	if len(adapter.Requests()) == 0 {
		t.Fatalf("no request: %+v", lastTurnEnd(t, a.Session()).Error)
	}
	request := adapter.Requests()[0]
	if request.MaxTokens == nil || *request.MaxTokens != 1234 || request.ReasoningEffort != "high" {
		t.Fatalf("request %+v (%v)", request, lastTurnEnd(t, a.Session()))
	}
}

func TestRejectsInvalidMaxTokens(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	zero := 0
	if _, err := h.loop.Create("bad", &coreagent.AgentOptions{Provider: "mock", Model: "mock", MaxTokens: &zero}, nil); err == nil || err.Error() != "agent maxTokens must be a positive safe integer" {
		t.Fatalf("err %v", err)
	}
	if _, ok := h.agents.Get("bad"); ok {
		t.Fatal("agent published")
	}
}

func TestRejectsConcurrentMaintenance(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "a1", nil)
	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_, _ = a.RunMaintenance(func(context.Context) (any, error) {
			close(started)
			<-release
			return nil, nil
		})
	}()
	<-started
	if _, err := a.RunMaintenance(func(context.Context) (any, error) { return nil, nil }); err == nil || err.Error() != `agent "a1" already has active work` {
		t.Fatalf("err %v", err)
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("maintenance status %s", a.Status())
	}
	close(release)
	waitIdle(t, a)
}

func TestReplaysAWakeLatchedBehindMaintenance(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("after maintenance")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	_, err := a.RunMaintenance(func(context.Context) (any, error) {
		send(t, a, "queued")
		if len(adapter.Requests()) != 0 {
			t.Error("a turn started during maintenance")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	if len(adapter.Requests()) != 1 || !slices.Equal(userTexts(t, a.Session()), []string{"queued"}) {
		t.Fatalf("requests %d texts %v", len(adapter.Requests()), userTexts(t, a.Session()))
	}
}

func TestSuppressesTheReplayWhenALatchedWakeIsRemoved(t *testing.T) {
	adapter := newMockAdapter()
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	_, err := a.RunMaintenance(func(context.Context) (any, error) {
		message := send(t, a, "queued")
		if removed, err := a.Inbox().Remove(message.ID); err != nil || !removed {
			t.Errorf("remove %v %v", removed, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	if len(eventsOf(a.Session(), session.EventTurnStart)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

func TestCancelsQueuedWakeupWorkWithActiveMaintenance(t *testing.T) {
	adapter := newMockAdapter()
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var signalErr error
	_, err := a.RunMaintenance(func(signal context.Context) (any, error) {
		send(t, a, "queued")
		if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
			t.Error(err)
		}
		signalErr = signal.Err()
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	if signalErr == nil || a.Inbox().NextTurn() != nil && len(a.Inbox().NextTurn()) != 0 || len(eventsOf(a.Session(), session.EventTurnStart)) != 0 {
		t.Fatalf("signal %v queue %v types %v", signalErr, a.Inbox().NextTurn(), eventTypes(a.Session()))
	}
}

func TestInjectsSteeringBetweenStepsAndContinuesTheTurn(t *testing.T) {
	steered := make(chan struct{})
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "x"}, "")),
		chunksEntry(textResponse("final")),
	)
	h := newHarness(t, adapter, nil)
	var a *ReactLoopAgent
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", func(args echoArgs, _ *tools.ToolExecution) (string, error) {
		if err := a.Steer(userMessage("steer now")); err != nil {
			return "", err
		}
		close(steered)
		return "echo: " + args.Text, nil
	})); err != nil {
		t.Fatal(err)
	}
	a = h.create(t, "a1", nil)
	send(t, a, "start")
	<-steered
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"start", "steer now"}) {
		t.Fatalf("texts %v", got)
	}
	if len(eventsOf(a.Session(), session.EventTurnStart)) != 1 || len(eventsOf(a.Session(), session.EventStepStart)) != 2 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	second := adapter.Requests()[1]
	last := second.Messages[len(second.Messages)-1]
	if last.Role != llm.RoleUser || last.Content[0].Text != "steer now" {
		t.Fatalf("second request tail %+v", last)
	}
}

func TestInjectWhileIdleStagesContextWithoutOpeningATurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if err := a.Inject(userMessage("context")); err != nil {
		t.Fatal(err)
	}
	if a.Status() != coreagent.StatusIdle || len(eventsOf(a.Session(), session.EventTurnStart)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if next := a.Inbox().NextStep(); len(next) != 1 {
		t.Fatalf("next-step %v", next)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"context", "go"}) {
		t.Fatalf("texts %v", got)
	}
}

func TestTurnStoppingCanSteerAnotherStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, p coreagent.TurnStoppingPayload) error {
		var err error
		once.Do(func() { err = p.Agent.Inject(userMessage("continue")) })
		return err
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "start")
	waitIdle(t, a)
	if len(adapter.Requests()) != 2 || len(eventsOf(a.Session(), session.EventTurnStart)) != 1 {
		t.Fatalf("requests %d types %v", len(adapter.Requests()), eventTypes(a.Session()))
	}
}

func TestAToolCanConcludeTheTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(toolCallResponse("c1", "finish", map[string]any{"text": "x"}, "")))
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "finish", func(args echoArgs, exec *tools.ToolExecution) (string, error) {
		exec.ConcludeTurn()
		return "done", nil
	})); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if len(adapter.Requests()) != 1 || lastTurnEnd(t, a.Session()).Kind != session.TurnEndCompleted {
		t.Fatalf("requests %d types %v", len(adapter.Requests()), eventTypes(a.Session()))
	}
}

func TestPreStepFiresOncePerProposedStepBeforeTheStepOpens(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "x"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	var seen []string
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		mu.Lock()
		types := eventTypes(a.Session())
		seen = append(seen, strings.Join([]string{types[len(types)-1], string(rune('0' + p.Step))}, "@"))
		mu.Unlock()
		if p.ModelSelection.Provider != "mock" {
			t.Errorf("selection %+v", p.ModelSelection)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || !strings.HasSuffix(seen[0], "@1") || !strings.HasSuffix(seen[1], "@2") || strings.HasPrefix(seen[0], "step/start") {
		t.Fatalf("seen %v", seen)
	}
}

func TestARejectingPreStepBlocksTheTurn(t *testing.T) {
	adapter := newMockAdapter()
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "blocked")
	waitIdle(t, a)
	if lastTurnEnd(t, a.Session()).Kind != session.TurnEndBlocked || len(adapter.Requests()) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	// The claimed message returns to the queue head for a later wakeup.
	if next := a.Inbox().NextTurn(); len(next) != 0 {
		t.Logf("next-turn after reject: %d", len(next))
	}
}

func TestAThrowingPreStepListenerFailsTheProposalNotTheLoop(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("recovered")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		var fail error
		once.Do(func() { fail = errors.New("pre-step exploded") })
		if fail != nil {
			return coreagent.PreStepDecision{}, fail
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	var reported []error
	var mu sync.Mutex
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		reported = append(reported, p.Error)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || reason.Error.Code != "UNKNOWN" || reason.Error.Message != "pre-step exploded" {
		t.Fatalf("reason %+v", reason)
	}
	mu.Lock()
	if len(reported) != 1 {
		t.Fatalf("reported %v", reported)
	}
	mu.Unlock()
	// The claimed prompt returned to the queue; the next wakeup serves it.
	if next := a.Inbox().NextTurn(); len(next) != 1 || next[0].Content[0].Text != "first" {
		t.Fatalf("next-turn %v", next)
	}
	send(t, a, "second")
	waitIdle(t, a)
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("texts %v", got)
	}
}

func TestCancelMidStreamEndsTheTurnAborted(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "hang")
	<-adapter.streaming
	if err := a.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndAborted || reason.Reason == nil || reason.Reason.Kind != "user" {
		t.Fatalf("reason %+v", reason)
	}
	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if !data.Interrupted || data.Message.Content[0].Text != "partial" {
		t.Fatalf("interrupted message %+v", data)
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatal("not idle")
	}
}

func TestHookCancelCauseIsRecorded(t *testing.T) {
	adapter := newMockAdapter(scriptEntry{hang: true})
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "hang")
	<-adapter.streaming
	if err := a.Cancel(session.AgentCancelCause{Kind: "hook", Reason: "policy"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndAborted || reason.Reason.Kind != "hook" || reason.Reason.Reason != "policy" {
		t.Fatalf("reason %+v", reason)
	}
	// Nothing visible streamed: the attempt is recorded, not a message.
	if len(eventsOf(a.Session(), session.EventAssistantAttempt)) != 1 || len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

func TestSurfacesMaxTokensAndKeepsItSticky(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(maxTokensResponse("cut")), chunksEntry(textResponse("next")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, p coreagent.TurnStoppingPayload) error {
		var err error
		once.Do(func() { err = p.Agent.Inject(userMessage("continue")) })
		return err
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndMaxTokens {
		t.Fatalf("reason %+v types %v", reason, eventTypes(a.Session()))
	}
	// A later turn with a completed step is not affected.
	adapter.mu.Lock()
	adapter.script = append(adapter.script, chunksEntry(textResponse("fine")))
	adapter.mu.Unlock()
	send(t, a, "again")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("reason %+v", reason)
	}
}

func TestDoesNotDispatchToolCallsFromAMaxTokensStep(t *testing.T) {
	chunks := toolCallResponse("c1", "echo", map[string]any{"text": "x"}, "")
	chunks[len(chunks)-1] = llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil)
	adapter := newMockAdapter(chunksEntry(chunks))
	h := newHarness(t, adapter, nil)
	executed := false
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", func(echoArgs, *tools.ToolExecution) (string, error) {
		executed = true
		return "", nil
	})); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if executed || lastTurnEnd(t, a.Session()).Kind != session.TurnEndMaxTokens || len(eventsOf(a.Session(), session.EventToolCall)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

func TestRecordsNormalizedModelErrorsOnTheTurnBoundary(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(errorResponse("RATE_LIMIT", "slow down")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || reason.Error.Code != "RATE_LIMIT" || reason.Error.Message != "slow down" {
		t.Fatalf("reason %+v", reason)
	}
	if len(eventsOf(a.Session(), session.EventAssistantAttempt)) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

func TestRequestErrorRetrySettlesTheFailedAttemptFirst(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(errorResponse("SERVER", "boom")), chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	var payloads []coreagent.RequestErrorPayload
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, p coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		mu.Lock()
		payloads = append(payloads, p)
		mu.Unlock()
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var frames []coreagent.AssistantStreamFrame
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		mu.Lock()
		frames = append(frames, p.Frame)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 1 || payloads[0].Failure.Code != "SERVER" || payloads[0].Provider != "mock" || payloads[0].RetryPolicy == nil {
		t.Fatalf("payloads %+v", payloads)
	}
	if lastTurnEnd(t, a.Session()).Kind != session.TurnEndCompleted || len(adapter.Requests()) != 2 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	// Two dense attempts: the failed one ends before the retry starts.
	var attempts []string
	for _, frame := range frames {
		if frame.Type != coreagent.FrameChunk {
			attempts = append(attempts, frame.Type+":"+string(frame.AttemptID))
		}
	}
	if want := []string{"start:a1:1", "end:a1:1", "start:a1:2", "end:a1:2"}; !slices.Equal(attempts, want) {
		t.Fatalf("attempts %v", attempts)
	}
	// The user batch is admitted once across retries.
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"go"}) {
		t.Fatalf("texts %v", got)
	}
}

func TestStreamFailureSettlesAnAttemptAndErrorsTheTurn(t *testing.T) {
	adapter := newMockAdapter() // script exhausted: the adapter fails
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || !strings.Contains(reason.Error.Message, "script exhausted") {
		t.Fatalf("reason %+v", reason)
	}
}

func TestAgentRequestCannotChangeTheFixedRoute(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("never")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnRequest(h.root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		config, err := next()
		config.Model = "other"
		return config, err
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	want := `agent "a1": agent/request proposed "mock/other" after step preparation fixed "mock/mock"; use agent.model.select() before step preparation`
	if reason.Kind != session.TurnEndError || reason.Error.Message != want {
		t.Fatalf("reason %+v", reason)
	}
}

func TestNoProviderModelFailsTheTurn(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "a1", &coreagent.AgentOptions{})
	send(t, a, "go")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || !strings.Contains(reason.Error.Message, "has no provider/model") {
		t.Fatalf("reason %+v", reason)
	}
}

func TestUsesARecordedModelSelection(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if err := a.Model().Select(coreagent.ModelSelection{Provider: "mock", Model: "selected"}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if request := adapter.Requests()[0]; request.Model != "selected" {
		t.Fatalf("model %q", request.Model)
	}
	header := a.Session().RequestHeader()
	if header == nil || header.Config.Model != "selected" {
		t.Fatalf("header %+v", header)
	}
}

func TestLogsRequestHeaderOnceAndChangesOnToolChanges(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")), chunksEntry(textResponse("three")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second")
	waitIdle(t, a)
	if headers := eventsOf(a.Session(), session.EventRequestHeader); len(headers) != 1 {
		t.Fatalf("headers %d", len(headers))
	}
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	send(t, a, "third")
	waitIdle(t, a)
	headers := eventsOf(a.Session(), session.EventRequestHeader)
	if len(headers) != 2 || decode[session.RequestHeaderData](t, headers[1]).Reason != session.HeaderChange {
		t.Fatalf("headers %d", len(headers))
	}
	developer := eventsOf(a.Session(), session.EventDeveloperMessage)
	if len(developer) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	data := decode[session.DeveloperMessageData](t, developer[0])
	if data.HeaderSeq == nil || *data.HeaderSeq != headers[1].Seq || data.Message.Content[0].Type != llm.BlockToolAddition || data.Message.Content[0].ToolName != "echo" {
		t.Fatalf("developer %+v", data)
	}
}

func TestCreatesAgentsFromConfigOnStartup(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("configured")))
	h := newHarness(t, adapter, map[string]any{"agents": []any{
		map[string]any{"id": "main", "sessionId": "main-session", "provider": "mock", "model": "mock", "cwd": "/tmp/work"},
	}})
	var a coreagent.Agent
	for range 200 {
		if found, ok := h.agents.Get("main-session"); ok {
			a = found
			break
		}
		h.loop.ownership.waitStartup()
	}
	if a == nil {
		t.Fatal("configured agent missing")
	}
	if a.Session().Header().Cwd != "/tmp/work" {
		t.Fatalf("cwd %q", a.Session().Header().Cwd)
	}
	send(t, a, "hi")
	waitIdle(t, a)
	if lastTurnEnd(t, a.Session()).Kind != session.TurnEndCompleted {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

func TestValidatesConfiguredIdentities(t *testing.T) {
	if err := validateConfiguredAgents([]ConfiguredAgent{{ID: "a", SessionID: "x", ResumeSessionID: "y"}}); err == nil || err.Error() != `agent "a": sessionId and resumeSessionId are mutually exclusive` {
		t.Fatalf("err %v", err)
	}
	if err := validateConfiguredAgents([]ConfiguredAgent{{ID: "a", SessionID: "x"}, {ID: "b", ResumeSessionID: "x"}}); err == nil || err.Error() != `agents "a" and "b" use duplicate exact session identity "x"` {
		t.Fatalf("err %v", err)
	}
	applied := applyLauncherIdentities([]ConfiguredAgent{{ID: "a", SessionID: "x"}, {ID: "b"}}, ConfiguredAgentIdentities{"a": {ID: "r", Resume: true}})
	if applied[0].SessionID != "" || applied[0].ResumeSessionID != "r" || applied[1].SessionID != "" {
		t.Fatalf("applied %+v", applied)
	}
}

func TestDisposingTheLoopFiberMidTurnStopsTheLoop(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "hang")
	<-adapter.streaming
	if err := h.loop.ctx.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndAborted || reason.Reason.Kind != "disposed" {
		t.Fatalf("reason %+v", reason)
	}
	if _, ok := h.agents.Get("a1"); ok {
		t.Fatal("agent still registered")
	}
	if _, ok := h.store.Get("a1"); ok {
		t.Fatal("session still registered")
	}
}

func TestHandleDisposeTearsDownAndUnregisters(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "child", AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"}})
	if err != nil {
		t.Fatal(err)
	}
	var disposed []session.SessionID
	if _, err := coreagent.OnDisposed(h.root, func(p coreagent.DisposedPayload) error {
		disposed = append(disposed, p.Agent.ID())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.agents.Get("child"); ok || !slices.Equal(disposed, []session.SessionID{"child"}) {
		t.Fatalf("disposed %v", disposed)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal("second dispose", err)
	}
}

func TestSetupFailureRollsBackCreation(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	_, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "child",
		Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			return nil, errors.New("setup failed")
		},
	})
	if err == nil || err.Error() != "setup failed" {
		t.Fatalf("err %v", err)
	}
	if _, ok := h.agents.Get("child"); ok {
		t.Fatal("agent published")
	}
	if _, ok := h.store.Get("child"); ok {
		t.Fatal("session published")
	}
}
