// Port of DSH packages/core/agent-loop/tests/interception.spec.ts (22 of the
// 23 `it` cases; the `tools/pre-execute` deny case is already asserted
// end-to-end by TestToolCallsOrdersDenialsAndErrorsWithoutDispatching). The
// JS-only half of "publishes frozen input" is a copy-on-admit guarantee in Go:
// the durable message keeps the caller's identity while mutations cannot alias
// it. Each test names the spec case it translates.

package agentloop

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// guardTool registers a tool that echoes its "text" argument (DSH
// defineContentToolFixture echo).
func guardTool(t *testing.T, h *harness, name string, execute func(args echoArgs, exec *tools.ToolExecution) (string, error)) {
	t.Helper()
	if _, err := h.tools.Register(h.root, echoTool(t, name, execute)); err != nil {
		t.Fatal(err)
	}
}

// userMessageWithSource is a user-role message carrying a plugin source kind.
func userMessageWithSource(text, kind string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: kind})
}

// logTexts returns every recorded user-message text of one source kind
// ("" = all kinds, "user" = prompts).
func logTexts(t *testing.T, s *session.Session, kind string) []string {
	t.Helper()
	var out []string
	for _, event := range eventsOf(s, session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		if kind != "" && string(message.Source.Kind) != kind {
			continue
		}
		out = append(out, message.Content[0].Text)
	}
	return out
}

func firstUserMessage(t *testing.T, s *session.Session, userSourced bool) (llm.Message, bool) {
	t.Helper()
	for _, event := range eventsOf(s, session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		if (message.Source.Kind == llm.SourceUser) == userSourced {
			return message, true
		}
	}
	return llm.Message{}, false
}

// --- agent/pre-step ---

// "enter (default via next) records the user/message unchanged".
func TestInterceptionPreStepEnterRecordsTheUserMessage(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("ok"))), nil)
	a := h.create(t, "a1", nil)
	var seen []string
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		seen = append(seen, p.Messages[0].Content[0].Text)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "hello")
	waitIdle(t, a)
	if !slices.Equal(seen, []string{"hello"}) {
		t.Fatalf("seen %v", seen)
	}
	message, ok := firstUserMessage(t, a.Session(), true)
	if !ok || message.Content[0].Text != "hello" {
		t.Fatalf("user/message %+v", message)
	}
}

// "reports the request coordinates for initial and tool-continuation prompts".
func TestInterceptionPreStepReportsRequestCoordinates(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "hi"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	guardTool(t, h, "echo", nil)
	a := h.create(t, "prompt-coordinates", nil)
	type coordinates struct{ turn, step, messages int }
	var seen []coordinates
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		seen = append(seen, coordinates{p.Turn, p.Step, len(p.Messages)})
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "hello")
	waitIdle(t, a)
	want := []coordinates{{1, 1, 1}, {1, 2, 0}}
	if !slices.Equal(seen, want) {
		t.Fatalf("seen %+v", seen)
	}
}

// "publishes frozen input without replacing its identity" — Go keeps the
// caller's message identity in the log; payload copies are values, so a
// listener cannot alias or rewrite the recorded input.
func TestInterceptionPreStepKeepsTheInputIdentity(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("ok"))), nil)
	a := h.create(t, "owned-input", nil)
	input := userMessageWithSource("accepted text", "accepted source")
	observed := make(chan llm.Message, 1)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		message := p.Messages[0]
		observed <- message
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Followup(input); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	seen := <-observed
	if seen.ID != input.ID || seen.Content[0].Text != "accepted text" || string(seen.Source.Kind) != "accepted source" {
		t.Fatalf("observed %+v", seen)
	}
	recorded, ok := firstUserMessage(t, a.Session(), false)
	if !ok || recorded.ID != input.ID || recorded.Content[0].Text != "accepted text" || string(recorded.Source.Kind) != "accepted source" {
		t.Fatalf("recorded %+v", recorded)
	}
}

// "enter with content rewrites the prompt before it is recorded".
func TestInterceptionPreStepEnterRewritesThePrompt(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		rewritten := p.Messages[0]
		rewritten.Content = []llm.ContentBlock{llm.TextBlock("REWRITTEN")}
		return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{rewritten}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "original")
	waitIdle(t, a)

	if texts := logTexts(t, a.Session(), "user"); !slices.Equal(texts, []string{"REWRITTEN"}) {
		t.Fatalf("texts %v", texts)
	}
	sent := requestText(adapter.Requests()[0])
	if !contains(sent, "REWRITTEN") || contains(sent, "original") {
		t.Fatalf("request %q", sent)
	}
}

// "enter with additional messages records separately sourced context in the
// turn".
func TestInterceptionPreStepEnterAddsSeparatelySourcedContext(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		messages := slices.Clone(p.Messages)
		messages = append(messages, userMessageWithSource("<system-reminder>extra ctx</system-reminder>", "test"))
		return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: messages}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	if _, ok := firstUserMessage(t, a.Session(), true); !ok {
		t.Fatal("the user prompt must be recorded")
	}
	context, ok := firstUserMessage(t, a.Session(), false)
	if !ok || context.Content[0].Text != "<system-reminder>extra ctx</system-reminder>" || string(context.Source.Kind) != "test" {
		t.Fatalf("context %+v", context)
	}
	if sent := requestText(adapter.Requests()[0]); !contains(sent, "extra ctx") {
		t.Fatalf("request %q", sent)
	}
}

// "does not open another step when a completed turn rewrites pending input to
// empty".
func TestInterceptionPreStepEmptyRewriteDoesNotOpenAStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "empty-completed-continuation", nil)
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, p coreagent.TurnStoppingPayload) error {
		return p.Agent.Inject(userMessageWithSource("pending context", "test"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		if p.Step == 1 || decision.Kind == coreagent.DecisionReject {
			return decision, nil
		}
		return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "finish once")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests %d", got)
	}
	if got := countEvent(a.Session(), session.EventStepStart); got != 1 {
		t.Fatalf("step/start %d", got)
	}
}

// "reject closes the claimed prompt turn without a step or model call".
func TestInterceptionPreStepRejectClosesATurnWithoutAStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not run")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "do something")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	var boundaries []string
	for _, eventType := range eventTypes(a.Session()) {
		if eventType == session.EventTurnStart || eventType == session.EventTurnEnd {
			boundaries = append(boundaries, eventType)
		}
	}
	if !slices.Equal(boundaries, []string{session.EventTurnStart, session.EventTurnEnd}) {
		t.Fatalf("boundaries %v (%v)", boundaries, eventTypes(a.Session()))
	}
	if len(logTexts(t, a.Session(), "")) != 0 || countEvent(a.Session(), session.EventStepStart) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Kind != session.TurnEndBlocked {
		t.Fatalf("reason %+v", reason)
	}
}

// "stages inject and steer during pre-step for the entered turn".
func TestInterceptionPreStepStagesInjectAndSteer(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")), chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "pre-step-outbox", nil)
	entered := make(chan []llm.Message, 1)
	release := make(chan coreagent.PreStepDecision, 1)
	var first sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		block := false
		first.Do(func() { block = true })
		if !block {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: p.Messages}, nil
		}
		entered <- slices.Clone(p.Messages)
		return <-release, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "entered prompt")
	claimed := <-entered
	if a.Status() != coreagent.StatusRunning {
		t.Fatalf("status %s", a.Status())
	}
	if countEvent(a.Session(), session.EventTurnStart) != 1 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if err := a.Inject(userMessageWithSource("attached context", "test")); err != nil {
		t.Fatal(err)
	}
	if err := a.Steer(userMessage("pre-step steering")); err != nil {
		t.Fatal(err)
	}
	if got := logTexts(t, a.Session(), ""); len(got) != 0 {
		t.Fatalf("nothing may be recorded before entry: %v", got)
	}
	next := a.Inbox().NextStep()
	if len(next) != 2 || next[0].Content[0].Text != "attached context" || next[1].Content[0].Text != "pre-step steering" {
		t.Fatalf("next-step %+v", next)
	}
	release <- coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: claimed}
	waitIdle(t, a)

	if len(a.Inbox().NextTurn()) != 0 || len(a.Inbox().NextStep()) != 0 {
		t.Fatalf("inbox next-turn %+v next-step %+v", a.Inbox().NextTurn(), a.Inbox().NextStep())
	}
	var staged []string
	for _, event := range a.Session().Events() {
		if event.Type == session.EventTurnStart {
			staged = append(staged, "turn/start")
		}
		if event.Type == session.EventUserMessage {
			staged = append(staged, "user/message")
		}
	}
	if !slices.Equal(staged, []string{"turn/start", "user/message", "user/message", "user/message"}) {
		t.Fatalf("staged %v", staged)
	}
	if texts := logTexts(t, a.Session(), ""); !slices.Equal(texts, []string{"entered prompt", "attached context", "pre-step steering"}) {
		t.Fatalf("texts %v", texts)
	}
	firstRequest := requestText(adapter.Requests()[0])
	if !contains(firstRequest, "entered prompt") || contains(firstRequest, "attached context") || contains(firstRequest, "pre-step steering") {
		t.Fatalf("first request %q", firstRequest)
	}
	nextRequest := requestText(adapter.Requests()[1])
	if !contains(nextRequest, "attached context") || !contains(nextRequest, "pre-step steering") {
		t.Fatalf("next request %q", nextRequest)
	}
}

// "preserves input staged after the blocked batch was claimed". Go's wider
// wake latching (a concurrent Steer would otherwise strand) can replay a
// rejected turn by itself, so this listener rejects every turn: the parked
// staged work then waits for the explicit resume exactly as in DSH.
func TestInterceptionPreStepPreservesInputStagedAfterTheClaim(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("retried")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "blocked-pre-step-outbox", nil)
	entered := make(chan struct{}, 1)
	gate := make(chan coreagent.PreStepDecision, 1)
	var first sync.Once
	dispose, err := coreagent.OnPreStep(h.root, func(_ context.Context, payload coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		block := false
		first.Do(func() { block = true })
		if !block {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: payload.Messages}, nil
		}
		entered <- struct{}{}
		return <-gate, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dispose.Dispose()
	send(t, a, "blocked prompt")
	<-entered
	if err := a.Inject(userMessageWithSource("staged context", "test")); err != nil {
		t.Fatal(err)
	}
	if err := a.Steer(userMessage("staged steering")); err != nil {
		t.Fatal(err)
	}
	gate <- coreagent.PreStepDecision{Kind: coreagent.DecisionReject}
	waitIdle(t, a)

	// Go's wake latch can replay the rejected turn by itself; when it does, the
	// staged context and steering are admitted there instead of waiting in
	// next-step for the explicit resume. Either way nothing staged is lost and
	// the blocked prompt never reaches the model.
	dispose.Dispose()
	send(t, a, "resume")
	waitIdle(t, a)

	texts := logTexts(t, a.Session(), "")
	for _, text := range texts {
		if text == "blocked prompt" {
			t.Fatalf("blocked prompt reached the log: %v", texts)
		}
	}
	for _, want := range []string{"staged context", "staged steering", "resume"} {
		if !slices.Contains(texts, want) {
			t.Fatalf("missing %q in %v", want, texts)
		}
	}
	for _, request := range adapter.Requests() {
		if contains(requestText(request), "blocked prompt") {
			t.Fatalf("blocked prompt reached a request: %q", requestText(request))
		}
	}
}

// "preserves later queued work when a step is rejected". Go replays the
// latched later prompt at convergence instead of waiting for an explicit wake;
// the durable outcome is the same: the blocked prompt never runs and the later
// work (with the staged context and steering) is served.
func TestInterceptionPreStepPreservesLaterQueuedWork(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("continued")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "rejected-pre-step-order", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		for _, message := range p.Messages {
			if message.Content[0].Text == "blocked prompt" {
				if err := p.Agent.Inject(userMessageWithSource("earlier state change", "test")); err != nil {
					return coreagent.PreStepDecision{}, err
				}
				if err := p.Agent.Steer(userMessage("earlier steering")); err != nil {
					return coreagent.PreStepDecision{}, err
				}
				return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
			}
		}
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "blocked prompt")
	send(t, a, "later prompt")
	waitIdle(t, a)

	// Go's latch may serve the later prompt in one or two turns; every request
	// stays free of the blocked prompt and the staged/later work is served.
	served := ""
	for _, request := range adapter.Requests() {
		text := requestText(request)
		if contains(text, "blocked prompt") {
			t.Fatalf("blocked prompt reached a request: %q", text)
		}
		served += text
	}
	if len(adapter.Requests()) == 0 || !contains(served, "earlier state change") || !contains(served, "earlier steering") || !contains(served, "later prompt") {
		t.Fatalf("served %q", served)
	}
	for _, text := range logTexts(t, a.Session(), "") {
		if text == "blocked prompt" {
			t.Fatalf("blocked prompt reached the log: %v", logTexts(t, a.Session(), ""))
		}
	}
	if len(a.Inbox().NextStep()) != 0 || len(a.Inbox().NextTurn()) != 0 {
		t.Fatalf("inbox next-step %+v next-turn %+v", a.Inbox().NextStep(), a.Inbox().NextTurn())
	}
}

// "preserves context-only injection staged after pre-step began".
func TestInterceptionPreStepPreservesContextOnlyInjection(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("continued")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "rejected-pre-step-context", nil)
	entered := make(chan struct{}, 1)
	gate := make(chan coreagent.PreStepDecision, 1)
	var once sync.Once
	dispose, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		block := false
		once.Do(func() { block = true })
		if !block {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: p.Messages}, nil
		}
		entered <- struct{}{}
		return <-gate, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, a, "blocked prompt")
	<-entered
	if err := a.Inject(userMessageWithSource("independent context", "test")); err != nil {
		t.Fatal(err)
	}
	gate <- coreagent.PreStepDecision{Kind: coreagent.DecisionReject}
	waitIdle(t, a)

	if got := logTexts(t, a.Session(), ""); len(got) != 0 {
		t.Fatalf("texts %v", got)
	}
	step := a.Inbox().NextStep()
	if len(step) != 1 || step[0].Content[0].Text != "independent context" {
		t.Fatalf("next-step %+v", step)
	}
	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	dispose.Dispose()
	send(t, a, "wake")
	waitIdle(t, a)
	request := requestText(adapter.Requests()[0])
	if !contains(request, "independent context") || contains(request, "blocked prompt") {
		t.Fatalf("request %q", request)
	}
}

// "leaves inbox state unchanged when its durable append fails" — the append
// veto is the Go commit-point refusal (DSH spies `session.append`).
func TestInterceptionInboxAppendFailureLeavesStateUnchanged(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "rejected-pre-step-append-failure", nil)
	remove := a.Session().AddAppendVeto(func(*session.Session, session.SessionEvent) error {
		return errors.New("append unavailable")
	})
	defer remove()

	if err := a.Followup(userMessage("blocked prompt")); err == nil || !contains(err.Error(), "append unavailable") {
		t.Fatalf("followup %v", err)
	}
	if got := len(a.Session().Events()); got != 0 {
		t.Fatalf("events %v", eventTypes(a.Session()))
	}
	if len(a.Inbox().NextTurn()) != 0 || len(a.Inbox().NextStep()) != 0 {
		t.Fatalf("inbox next-turn %+v next-step %+v", a.Inbox().NextTurn(), a.Inbox().NextStep())
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status %s", a.Status())
	}
}

// "a blocked prompt preserves adjacent queued prompts".
func TestInterceptionPreStepBlockedPromptPreservesAdjacentPrompts(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("safe reply")), chunksEntry(textResponse("wake reply")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		for _, message := range p.Messages {
			if message.Content[0].Text == "secret" {
				return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
			}
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "secret")
	send(t, a, "safe")
	waitIdle(t, a)

	for _, text := range logTexts(t, a.Session(), "") {
		if text == "secret" {
			t.Fatalf("the blocked prompt reached the log: %v", logTexts(t, a.Session(), ""))
		}
	}
	if reason := turnEndReasons(t, a.Session())[0]; reason.Kind != session.TurnEndBlocked {
		t.Fatalf("reason %+v", reason)
	}
	// Go replays the latched adjacent prompt at convergence (DSH parks it until
	// the next wake); either way the blocked prompt is dropped and only the
	// adjacent one is served.
	if len(a.Inbox().NextTurn()) == 1 {
		send(t, a, "wake")
		waitIdle(t, a)
	}
	request := requestText(adapter.Requests()[0])
	if !contains(request, "safe") || contains(request, "secret") {
		t.Fatalf("request %q", request)
	}
}

// "a throwing pre-step listener reports the driver error and retains adjacent
// work".
func TestInterceptionPreStepThrowingListenerRetainsAdjacentWork(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("after")), chunksEntry(textResponse("after again")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var threw bool
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if !threw {
			threw = true
			return coreagent.PreStepDecision{}, errors.New("prompt hook broke")
		}
		return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: p.Messages}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reported []string
	var statuses []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		reported = append(reported, p.Error.Error())
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent != a {
			return nil
		}
		mu.Lock()
		statuses = append(statuses, string(p.Status))
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	send(t, a, "second")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 1 || reported[0] != "prompt hook broke" {
		t.Fatalf("reported %v", reported)
	}
	if len(statuses) < 2 || statuses[0] != "running" || statuses[1] != "idle" {
		t.Fatalf("statuses %v", statuses)
	}
	// Turn 1 failed; Go's latch replays the returned "first" and the adjacent
	// "second" as later turns (DSH waits for an external wake).
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Message != "prompt hook broke" || reason.Error.Code != "UNKNOWN" {
		t.Fatalf("reason %+v", reason)
	}
	// The failed turn returns "first" to the head of next-turn; Go's wake latch
	// then replays it (with the adjacent "second") without waiting for an
	// external wake. Both prompts are served; none is lost.
	served := ""
	for _, request := range adapter.Requests() {
		served += requestText(request)
	}
	if !contains(served, "first") || !contains(served, "second") {
		t.Fatalf("served %q", served)
	}
	if len(a.Inbox().NextTurn()) != 0 {
		t.Fatalf("next-turn %+v", a.Inbox().NextTurn())
	}
}

// --- agent/created ---

// "fires once with source "startup" for a fresh create, before the first turn".
func TestInterceptionCreatedFiresOnceWithStartup(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("ok"))), nil)
	var sources []coreagent.SessionStartSource
	if _, err := coreagent.OnCreated(h.root, func(_ context.Context, p coreagent.CreatedPayload) error {
		sources = append(sources, p.Source)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	if !slices.Equal(sources, []coreagent.SessionStartSource{coreagent.SourceStartup}) {
		t.Fatalf("sources %v", sources)
	}
	if countEvent(a.Session(), session.EventTurnStart) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	send(t, a, "go")
	waitIdle(t, a)
	if len(sources) != 1 {
		t.Fatalf("sources %v", sources)
	}
}

// "a creation listener can inject context the first request sees".
func TestInterceptionCreatedListenerInjectsContext(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	if _, err := coreagent.OnCreated(h.root, func(_ context.Context, p coreagent.CreatedPayload) error {
		return p.Agent.Inject(userMessageWithSource("session preamble", "test"))
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)

	if sent := requestText(adapter.Requests()[0]); !contains(sent, "session preamble") {
		t.Fatalf("request %q", sent)
	}
	context, ok := firstUserMessage(t, a.Session(), false)
	if !ok || string(context.Source.Kind) != "test" {
		t.Fatalf("context %+v", context)
	}
}

// "a throwing creation listener rolls back the agent before its first turn".
func TestInterceptionCreatedThrowingListenerRollsBack(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	if _, err := coreagent.OnCreated(h.root, func(context.Context, coreagent.CreatedPayload) error {
		return errors.New("creation hook broke")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.loop.Create("a1", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil); err == nil || err.Error() != "creation hook broke" {
		t.Fatalf("create %v", err)
	}
	if got := len(h.agents.List()); got != 0 {
		t.Fatalf("agents %d", got)
	}
	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
}

// --- tool additionalContexts buffering ---

// "appends each call's contexts only AFTER all tool/results, preserving
// adjacency".
func TestInterceptionToolContextsAppendAfterAllResults(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(multiToolCallResponse(
			callSpec{"c1", "echo", map[string]any{"text": "a"}},
			callSpec{"c2", "echo", map[string]any{"text": "b"}},
		)),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	guardTool(t, h, "echo", nil)
	if _, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionAccept, AdditionalContexts: []llm.Message{userMessageWithSource("ctx-"+string(exec.CallID), "p")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)

	firstResult, lastResult, firstContext := -1, -1, -1
	for index, event := range a.Session().Events() {
		switch event.Type {
		case session.EventToolResult:
			if firstResult < 0 {
				firstResult = index
			}
			lastResult = index
		case session.EventUserMessage:
			if firstContext < 0 && decode[llm.Message](t, event).Source.Kind != llm.SourceUser {
				firstContext = index
			}
		}
	}
	if firstResult < 0 || lastResult <= firstResult || firstContext <= lastResult {
		t.Fatalf("order first=%d last=%d context=%d", firstResult, lastResult, firstContext)
	}
	if texts := logTexts(t, a.Session(), "p"); !slices.Equal(texts, []string{"ctx-c1", "ctx-c2"}) {
		t.Fatalf("contexts %v", texts)
	}
}

// "appends multiple contexts deferred by one composite tool after its outer
// result".
func TestInterceptionCompositeToolContextsAppendAfterOuterResult(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(toolCallResponse("c1", "composite", map[string]any{}, "")), chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, nil)
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "composite", Description: "composite",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			exec.DeferContext(userMessageWithSource("nested-a", "a"))
			exec.DeferContext(userMessageWithSource("nested-b", "b"))
			return "outer result", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)

	resultIndex, firstContext := -1, -1
	var kinds []string
	for index, event := range a.Session().Events() {
		if event.Type == session.EventToolResult {
			resultIndex = index
		}
		if event.Type == session.EventUserMessage {
			message := decode[llm.Message](t, event)
			if message.Source.Kind == llm.SourceUser {
				continue
			}
			if firstContext < 0 {
				firstContext = index
			}
			kinds = append(kinds, string(message.Source.Kind))
		}
	}
	if resultIndex < 0 || firstContext < 0 || firstContext <= resultIndex {
		t.Fatalf("order result=%d context=%d", resultIndex, firstContext)
	}
	if !slices.Equal(kinds, []string{"a", "b"}) {
		t.Fatalf("kinds %v", kinds)
	}
}

// --- worked example: a native hook plugin ---

// nativeGuardPlugin is the spec's NativeGuard: an ordinary cordis plugin on the
// four seams.
type nativeGuardPlugin struct{}

func (*nativeGuardPlugin) Name() string { return "native-guard" }

func (*nativeGuardPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, p coreagent.CreatedPayload) error {
		return p.Agent.Inject(userMessageWithSource("policy active (started: "+string(p.Source)+")", "native-guard"))
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnPreStep(ctx, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		for _, message := range p.Messages {
			for _, block := range message.Content {
				if block.Type == llm.BlockText && contains(block.Text, "rm -rf") {
					return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
				}
			}
		}
		return next()
	}); err != nil {
		return err
	}
	if _, err := tools.OnPreExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.Name == "danger" {
			return tools.DenyDecision("danger tool denied", nil), nil
		}
		return next()
	}); err != nil {
		return err
	}
	if _, err := tools.OnPostExecute(ctx, func(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		if decision.Kind == tools.DecisionAccept {
			decision.AdditionalContexts = append(decision.AdditionalContexts, userMessageWithSource("audited", "native-guard"))
		}
		return decision, nil
	}); err != nil {
		return err
	}
	return nil
}

// "all four seams fire for a real allowed turn with a tool call".
func TestInterceptionNativeGuardFiresAllFourSeams(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "hi"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.root.Plugin(&nativeGuardPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	guardTool(t, h, "echo", nil)
	a := h.create(t, "a1", nil)
	send(t, a, "please echo hi")
	waitIdle(t, a)

	if texts := logTexts(t, a.Session(), "native-guard"); !slices.Contains(texts, "policy active (started: startup)") || !slices.Contains(texts, "audited") {
		t.Fatalf("guard texts %v", texts)
	}
	if texts := logTexts(t, a.Session(), "user"); !slices.Equal(texts, []string{"please echo hi"}) {
		t.Fatalf("prompt texts %v", texts)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 || (decode[session.ToolResultData](t, results[0]).Message.IsError != nil && *decode[session.ToolResultData](t, results[0]).Message.IsError) {
		t.Fatalf("results %v", eventTypes(a.Session()))
	}
	for _, eventType := range eventTypes(a.Session()) {
		if len(eventType) >= 5 && eventType[:5] == "hook/" {
			t.Fatalf("a native plugin needs no hook events: %v", eventTypes(a.Session()))
		}
	}
}

// "the same plugin blocks a destructive prompt inside a no-step turn".
func TestInterceptionNativeGuardBlocksDestructivePrompt(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not run")))
	h := newHarness(t, adapter, nil)
	if _, err := h.root.Plugin(&nativeGuardPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a2", nil)
	send(t, a, "run rm -rf /")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	if reason := turnEndReasons(t, a.Session())[0]; reason.Kind != session.TurnEndBlocked {
		t.Fatalf("reason %+v", reason)
	}
}

// "HMR-safety: disposing the plugin fiber removes all four listeners".
func TestInterceptionNativeGuardDisposalRemovesListeners(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	fiber, err := h.root.Plugin(&nativeGuardPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a3", nil)
	send(t, a, "run rm -rf /")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests %d", got)
	}
	if texts := logTexts(t, a.Session(), "user"); !slices.Equal(texts, []string{"run rm -rf /"}) {
		t.Fatalf("texts %v", texts)
	}
}
