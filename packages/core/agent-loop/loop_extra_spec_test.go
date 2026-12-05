// Port of the remaining DSH packages/core/agent-loop/tests/loop.spec.ts cases:
// the attempt-settlement boundaries, declarative reasoning-effort validation,
// the empty-then-introduced system section, the runtime-context integration
// cases, the max-tokens anchors, and the turn-source/observer containment
// cases. Each test names the spec case it translates.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// streamFrames collects the live frames of one agent.
func streamFrames(t *testing.T, h *harness, a *ReactLoopAgent) func() []coreagent.AssistantStreamFrame {
	t.Helper()
	var mu sync.Mutex
	var frames []coreagent.AssistantStreamFrame
	if _, err := coreagent.OnAssistantStream(h.root, func(p coreagent.AssistantStreamPayload) error {
		if p.Agent.ID() != a.ID() {
			return nil
		}
		mu.Lock()
		frames = append(frames, p.Frame)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return func() []coreagent.AssistantStreamFrame {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(frames)
	}
}

// "abandons the live row when durable Assistant settlement is rejected".
func TestLoopAbandonsTheLiveRowWhenSettlementIsRejected(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("cannot commit"))), nil)
	a := h.create(t, "abandoned-assistant-attempt", nil)
	frames := streamFrames(t, h, a)
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventAssistantMessage {
			return errors.New("settlement rejected")
		}
		return nil
	})
	defer remove()
	send(t, a, "stream this")
	waitIdle(t, a)

	got := frames()
	if len(got) == 0 || got[len(got)-1].Type != coreagent.FrameEnd || got[len(got)-1].Outcome.Kind != "abandoned" {
		t.Fatalf("last frame %+v", got)
	}
	if len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
}

// "abandons a started live attempt when final block assembly fails".
func TestLoopAbandonsAStartedAttemptWhenAssemblyFails(t *testing.T) {
	// An external block never finishes, so the final assembly fails.
	chunks := []llm.StreamChunk{
		{Type: llm.ChunkBlockStart, Index: 0},
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks)), nil)
	a := h.create(t, "assistant-assembly-failure", nil)
	frames := streamFrames(t, h, a)
	send(t, a, "produce an incomplete external block")
	waitIdle(t, a)

	got := frames()
	var revisions []int
	for _, frame := range got {
		revisions = append(revisions, frame.Revision)
	}
	if want := []int{1, 2, 3, 4}; !slices.Equal(revisions, want) {
		t.Fatalf("revisions %v", revisions)
	}
	last := got[len(got)-1]
	if last.Type != coreagent.FrameEnd || last.Index != 2 || last.Outcome.Kind != "abandoned" {
		t.Fatalf("last frame %+v", last)
	}
	if len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 || len(eventsOf(a.Session(), session.EventAssistantAttempt)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndError {
		t.Fatalf("reason %+v", reason)
	}
}

// "does not emit an end frame when prepared dispatch throws before start".
//
// DSH's spy replaces `llm.prepareCall` so the prepared dispatch throws before
// the attempt opens. Go's adapter stream is lazy and the loop opens the attempt
// before its first pull, so the closest Go shape is a stream that fails on its
// first pull: the attempt is abandoned and the turn errors (PARITY.md
// deviation 24).
func TestLoopEmitsNoAssistantMessageWhenTheStreamFailsBeforeItsFirstChunk(t *testing.T) {
	h := newHarness(t, newMockAdapter(scriptEntry{failAfter: errors.New("dispatch failed before start")}), nil)
	a := h.create(t, "assistant-dispatch-throw", nil)
	frames := streamFrames(t, h, a)
	send(t, a, "fail before streaming")
	waitIdle(t, a)

	got := frames()
	// The llm service normalizes a stream failure into a finish chunk, so the
	// attempt opens and settles as `assistant/attempt`; no assistant message is
	// published and the turn errors.
	last := got[len(got)-1]
	if last.Type != coreagent.FrameEnd || last.Outcome == nil || last.Outcome.Kind != "committed" ||
		last.Outcome.EventType != session.EventAssistantAttempt {
		t.Fatalf("last frame %+v", last)
	}
	if len(eventsOf(a.Session(), session.EventAssistantMessage)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndError || reason.Error == nil ||
		!strings.Contains(reason.Error.Message, "dispatch failed before start") {
		t.Fatalf("reason %+v", reason)
	}
}

// "preserves the stream failure when its durable attempt settlement is also
// rejected".
func TestLoopPreservesTheStreamFailureOverASettlementFailure(t *testing.T) {
	streamFailure := errors.New("provider transport failed")
	settlementFailure := errors.New("attempt settlement rejected")
	h := newHarness(t, newMockAdapter(scriptEntry{chunks: textResponse("partial"), failAfter: streamFailure}), nil)
	a := h.create(t, "double-assistant-failure", nil)
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventAssistantAttempt {
			return settlementFailure
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
	var reported []error
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		if p.Agent.ID() == a.ID() {
			mu.Lock()
			reported = append(reported, p.Error)
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "stream this")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	var combined *AggregateError
	for _, err := range reported {
		var aggregate *AggregateError
		if errors.As(err, &aggregate) {
			combined = aggregate
		}
	}
	if combined == nil || len(combined.Errors) < 2 ||
		!strings.Contains(llm.ErrorChain(combined.Errors[0]), streamFailure.Error()) ||
		!errors.Is(combined.Errors[1], settlementFailure) {
		t.Fatalf("combined %#v (reported %v)", combined, reported)
	}
}

// "validates reasoning effort in declarative agent config".
func TestLoopValidatesDeclarativeReasoningEffort(t *testing.T) {
	if _, err := ConfigSchema.Validate(map[string]any{"agents": []any{
		map[string]any{"id": "configured-agent", "reasoningEffort": "high"},
	}}); err != nil {
		t.Fatalf("high effort: %v", err)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"agents": []any{
		map[string]any{"id": "configured-agent", "reasoningEffort": ""},
	}}); err == nil {
		t.Fatal("an empty reasoning effort was accepted")
	}
}

// "appends a newly introduced section after an initially empty assembly".
func TestLoopAppendsASectionAfterAnEmptyAssembly(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	var mu sync.Mutex
	empty := true
	remove, err := systemprompt.OnAssemble(h.root, func(ctx context.Context, assembly *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		mu.Lock()
		suppress := empty
		mu.Unlock()
		if !suppress {
			return next()
		}
		return &systemprompt.PromptPresentation{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a-empty-system-head", nil)
	send(t, a, "first")
	waitIdle(t, a)
	systemEvents := eventsOf(a.Session(), session.EventSystemMessage)
	if len(systemEvents) != 1 {
		t.Fatalf("system messages %v", eventTypes(a.Session()))
	}
	firstNode := systemEvents[0].Seq
	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("requests %d", len(requests))
	}

	mu.Lock()
	empty = false
	mu.Unlock()
	remove.Dispose()
	send(t, a, "second")
	waitIdle(t, a)
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests %d", len(requests))
	}
	var roles []string
	for _, message := range requests[1].Messages {
		roles = append(roles, message.Role)
	}
	if !slices.Equal(roles, []string{"user", "assistant", "system", "user"}) {
		t.Fatalf("second request roles %v", roles)
	}
	if requests[1].System != nil && *requests[1].System != "You are an AI agent powered by DeepSeek Harness." {
		t.Fatalf("system %q", *requests[1].System)
	}
	introduced := eventsOf(a.Session(), session.EventSystemMessage)
	if len(introduced) != 2 {
		t.Fatalf("system messages %v", eventTypes(a.Session()))
	}
	if got := eventsOf(a.Session(), session.EventSystemMessage)[0].Seq; got != firstNode {
		t.Fatalf("the first system node moved to %d", got)
	}
	var reasons []string
	for _, event := range eventsOf(a.Session(), session.EventRequestHeader) {
		reasons = append(reasons, string(decode[session.RequestHeaderData](t, event).Reason))
	}
	if !slices.Equal(reasons, []string{string(session.HeaderInitial)}) {
		t.Fatalf("header reasons %v", reasons)
	}
}

// --- runtime-context integration ---

// rcOwner registers one runtime context owned by the agent (DSH
// `ctx.systemPrompt.context({...})`).
func rcOwner(t *testing.T, a *ReactLoopAgent, entry systemprompt.PromptContext) *cordis.Disposer {
	t.Helper()
	disposer, err := a.services.prompt.Context(a.Ctx(), entry)
	if err != nil {
		t.Fatal(err)
	}
	return disposer
}

// runtimeContextEvents are the session's runtime-context user messages.
func runtimeContextEvents(s *session.Session) []session.SessionEvent {
	var out []session.SessionEvent
	for _, event := range eventsOf(s, session.EventUserMessage) {
		var message llm.Message
		if err := event.DecodeData(&message); err != nil {
			continue
		}
		if message.Source.Kind == SourceRuntimeContext {
			out = append(out, event)
		}
	}
	return out
}

// requestHasRuntimeContext reports whether one request carries a
// runtime-context user message (optionally containing fragment).
func requestHasRuntimeContext(request *llm.GenerateOptions, fragment string) bool {
	for _, message := range request.Messages {
		if message.Role != llm.RoleUser || message.Source.Kind != SourceRuntimeContext {
			continue
		}
		for _, block := range message.Content {
			if fragment == "" || strings.Contains(block.Text, fragment) {
				return true
			}
		}
	}
	return false
}

// "materializes changed runtime context at the history tail without rewriting
// the system header".
// renderedRuntimeContext is the first-materialization text (DSH's intro).
func renderedRuntimeContext(body string) string {
	return "<system-reminder>\nThe following information describes your current session:\n\n" + body + "\n</system-reminder>"
}

// renderedRuntimeContextReplacing is the replacing-materialization text.
func renderedRuntimeContextReplacing(body string) string {
	return "<system-reminder>\nThe following information describes your current session. It replaces earlier versions of this context, including any retained in conversation summaries.\n\n" + body + "\n</system-reminder>"
}

const rcClearedText = "<system-reminder>\nCurrent runtime context: none. Earlier runtime-context snapshots no longer apply.\n</system-reminder>"

func TestLoopMaterializesChangedRuntimeContextAtTheTail(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(textResponse("one")), chunksEntry(textResponse("two")),
		chunksEntry(textResponse("three")), chunksEntry(textResponse("four")),
		chunksEntry(textResponse("five")),
	)
	h := newHarness(t, adapter, nil)
	var mu sync.Mutex
	mode := "read-only"
	a := h.create(t, "a-runtime-context", nil)
	disposer := rcOwner(t, a, systemprompt.PromptContext{Name: "policy", TextFunc: func(*systemprompt.AssembleContext) string {
		mu.Lock()
		defer mu.Unlock()
		return "Mode: " + mode + "."
	}})

	send(t, a, "first")
	waitIdle(t, a)
	contexts := runtimeContextEvents(a.Session())
	if len(contexts) != 1 {
		t.Fatalf("contexts %d %v", len(contexts), eventTypes(a.Session()))
	}
	first := decode[llm.Message](t, contexts[0])
	if got := first.Content[0].Text; got != renderedRuntimeContext("Mode: read-only.") {
		t.Fatalf("first context %q", got)
	}

	send(t, a, "unchanged")
	waitIdle(t, a)
	if got := len(runtimeContextEvents(a.Session())); got != 1 {
		t.Fatalf("unchanged context re-emitted: %d", got)
	}
	mu.Lock()
	mode = "danger-full-access"
	mu.Unlock()
	send(t, a, "changed")
	waitIdle(t, a)
	contexts = runtimeContextEvents(a.Session())
	if len(contexts) != 2 {
		t.Fatalf("contexts %d", len(contexts))
	}
	changed := decode[llm.Message](t, contexts[1])
	if !strings.Contains(changed.Content[0].Text, "danger-full-access") {
		t.Fatalf("changed context %q", changed.Content[0].Text)
	}
	disposer.Dispose()
	send(t, a, "cleared")
	waitIdle(t, a)
	contexts = runtimeContextEvents(a.Session())
	if len(contexts) != 3 {
		t.Fatalf("contexts %d", len(contexts))
	}
	cleared := decode[llm.Message](t, contexts[2])
	if got := cleared.Content[0].Text; got != rcClearedText {
		t.Fatalf("cleared context %q", got)
	}
	send(t, a, "still clear")
	waitIdle(t, a)
	if got := len(runtimeContextEvents(a.Session())); got != 3 {
		t.Fatalf("contexts %d", got)
	}
	requests := adapter.Requests()
	if len(requests) != 5 {
		t.Fatalf("requests %d", len(requests))
	}
	if got := len(eventsOf(a.Session(), session.EventSystemMessage)); got != 1 {
		t.Fatalf("system messages %d", got)
	}
}

// "re-emits unchanged runtime context when a surface replacement removed the
// retained snapshot".
func TestLoopReEmitsUnchangedContextAfterASurfaceReplacement(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-runtime-context-compacted", nil)
	rcOwner(t, a, systemprompt.PromptContext{Name: "policy", Text: "Mode: read-only."})
	send(t, a, "first")
	waitIdle(t, a)
	contexts := runtimeContextEvents(a.Session())
	if len(contexts) != 1 {
		t.Fatalf("contexts %d", len(contexts))
	}
	if _, err := a.Session().Append(session.EventUserMessage, summaryMessage("compacted summary"),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(contexts[0].Seq, contexts[0].Seq), SourceEventSeqs: []session.SessionSeq{contexts[0].Seq}}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "after compaction")
	waitIdle(t, a)
	if got := len(runtimeContextEvents(a.Session())); got != 2 {
		t.Fatalf("contexts %d", got)
	}
	if !requestHasRuntimeContext(adapter.Requests()[1], "") {
		t.Fatal("the second request has no runtime context")
	}
}

// "reconciles runtime context replaced $timing the pre-step fallback"
// (it.each before/after).
func TestLoopReconcilesContextReplacedAroundThePreStepFallback(t *testing.T) {
	for _, timing := range []string{"before", "after"} {
		t.Run(timing, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
			h := newHarness(t, adapter, nil)
			a := h.create(t, "runtime-context-pre-step-"+timing, nil)
			rcOwner(t, a, systemprompt.PromptContext{Name: "directory", Required: true, Text: "Current working directory: /workspace."})
			send(t, a, "first")
			waitIdle(t, a)
			retained := runtimeContextEvents(a.Session())
			if len(retained) != 1 {
				t.Fatalf("contexts %d", len(retained))
			}
			replace := func() {
				if _, err := a.Session().Append(session.EventUserMessage, summaryMessage("compacted summary"),
					&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(retained[0].Seq, retained[0].Seq), SourceEventSeqs: []session.SessionSeq{retained[0].Seq}}); err != nil {
					t.Error(err)
				}
			}
			if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
				if timing == "before" {
					replace()
				}
				decision, err := next()
				if timing == "after" {
					replace()
				}
				return decision, err
			}); err != nil {
				t.Fatal(err)
			}
			send(t, a, "second")
			waitIdle(t, a)
			if got := len(runtimeContextEvents(a.Session())); got != 2 {
				t.Fatalf("contexts %d", got)
			}
			if !requestHasRuntimeContext(adapter.Requests()[1], "/workspace") {
				t.Fatal("the second request lost the required context")
			}
			if got := len(userSourceEvents(a.Session())); got != 2 {
				t.Fatalf("user messages %d", got)
			}
		})
	}
}

// userSourceEvents are the session's user-sourced user messages.
func userSourceEvents(s *session.Session) []session.SessionEvent {
	var out []session.SessionEvent
	for _, event := range eventsOf(s, session.EventUserMessage) {
		var message llm.Message
		if err := event.DecodeData(&message); err != nil {
			continue
		}
		if message.Source.Kind == llm.SourceUser {
			out = append(out, event)
		}
	}
	return out
}

// "replaces a stale owned snapshot at its accepted position and admits it
// once".
func TestLoopReplacesAStaleSnapshotAtItsAcceptedPosition(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "context-position", nil)
	var mu sync.Mutex
	current := "before"
	rcOwner(t, a, systemprompt.PromptContext{Name: "fact", TextFunc: func(*systemprompt.AssembleContext) string {
		mu.Lock()
		defer mu.Unlock()
		return current
	}})
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		mu.Lock()
		current = "after"
		mu.Unlock()
		// Re-order the admitted snapshot to the head of the batch: the snapshot
		// is materialized once, at its accepted position.
		var contextMessage *llm.Message
		rest := make([]llm.Message, 0, len(decision.Messages))
		for _, message := range decision.Messages {
			if message.Source.Kind == SourceRuntimeContext && contextMessage == nil {
				copied := message
				contextMessage = &copied
				continue
			}
			rest = append(rest, message)
		}
		if contextMessage != nil {
			decision.Messages = append([]llm.Message{*contextMessage}, rest...)
		}
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "accepted user")
	waitIdle(t, a)

	request := adapter.Requests()[0]
	var sources []string
	for _, message := range request.Messages {
		if message.Role == llm.RoleUser {
			sources = append(sources, message.Source.Kind)
		}
	}
	if !slices.Equal(sources, []string{SourceRuntimeContext, llm.SourceUser}) {
		t.Fatalf("user sources %v", sources)
	}
	var users []llm.Message
	for _, message := range request.Messages {
		if message.Role == llm.RoleUser {
			users = append(users, message)
		}
	}
	if len(users) != 2 || users[0].Content[0].Text != renderedRuntimeContext("after") || users[1].Content[0].Text != "accepted user" {
		t.Fatalf("user messages %+v", users)
	}
	if got := len(eventsOf(a.Session(), session.EventUserMessage)); got != 2 {
		t.Fatalf("user messages %d", got)
	}
}

// "drops an uncommitted optional snapshot suppressed after the pre-step
// fallback".
func TestLoopDropsAnOptionalSnapshotSuppressedAfterTheFallback(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("done")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "context-suppressed-at-admission", nil)
	rcOwner(t, a, systemprompt.PromptContext{Name: "fact", Text: "optional"})
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		if _, err := a.services.prompt.SuppressRuntimeContext(a.Ctx()); err != nil {
			t.Error(err)
		}
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "accepted user")
	waitIdle(t, a)
	var sources []string
	for _, message := range adapter.Requests()[0].Messages {
		if message.Role == llm.RoleUser {
			sources = append(sources, message.Source.Kind)
		}
	}
	if !slices.Equal(sources, []string{llm.SourceUser}) {
		t.Fatalf("user sources %v", sources)
	}
	if got := len(eventsOf(a.Session(), session.EventUserMessage)); got != 1 {
		t.Fatalf("user messages %d", got)
	}
}

// "commits no pending user or prompt when a context provider cancels
// admission".
func TestLoopCommitsNothingWhenAProviderCancelsAdmission(t *testing.T) {
	adapter := newMockAdapter()
	h := newHarness(t, adapter, nil)
	a := h.create(t, "context-canceled-at-admission", nil)
	var mu sync.Mutex
	evaluations := 0
	rcOwner(t, a, systemprompt.PromptContext{Name: "cancel", TextFunc: func(*systemprompt.AssembleContext) string {
		mu.Lock()
		evaluations++
		cancel := evaluations == 2
		mu.Unlock()
		if cancel {
			_ = a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
		return "pending"
	}})
	send(t, a, "do not commit")
	waitIdle(t, a)
	mu.Lock()
	got := evaluations
	mu.Unlock()
	if got != 2 {
		t.Fatalf("evaluations %d", got)
	}
	if len(adapter.Requests()) != 0 {
		t.Fatalf("requests %d", len(adapter.Requests()))
	}
	if len(eventsOf(a.Session(), session.EventUserMessage)) != 0 || len(eventsOf(a.Session(), session.EventSystemMessage)) != 0 {
		t.Fatalf("types %v", eventTypes(a.Session()))
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndAborted {
		t.Fatalf("reason %+v", reason)
	}
}

// "restores runtime context during a retry without admitting the user batch
// twice".
func TestLoopRestoresContextDuringARetry(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(textResponse("one")),
		chunksEntry(errorResponse("CONTEXT_LENGTH", "overflow")),
		chunksEntry(textResponse("two")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "runtime-context-retry", nil)
	rcOwner(t, a, systemprompt.PromptContext{Name: "directory", Required: true, Text: "Current working directory: /workspace."})
	send(t, a, "first")
	waitIdle(t, a)
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, _ coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		retained := runtimeContextEvents(a.Session())
		if len(retained) == 0 {
			t.Error("no retained context")
			return nil, nil
		}
		last := retained[len(retained)-1]
		if _, err := a.Session().Append(session.EventUserMessage, summaryMessage("compacted checkpoint"),
			&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(last.Seq, last.Seq), SourceEventSeqs: []session.SessionSeq{last.Seq}}); err != nil {
			t.Error(err)
		}
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "second")
	waitIdle(t, a)
	requests := adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests %d", len(requests))
	}
	if !requestHasRuntimeContext(requests[2], "") {
		t.Fatal("the retried request lost the runtime context")
	}
	if got := len(runtimeContextEvents(a.Session())); got != 2 {
		t.Fatalf("contexts %d", got)
	}
	if got := len(userSourceEvents(a.Session())); got != 2 {
		t.Fatalf("user messages %d", got)
	}
}

// "does not commit required runtime context after a pre-step $decision
// decision" (it.each reject/empty).
func TestLoopDoesNotCommitRequiredContextAfterAPreStepDecision(t *testing.T) {
	for _, decision := range []string{"reject", "empty"} {
		t.Run(decision, func(t *testing.T) {
			adapter := newMockAdapter()
			h := newHarness(t, adapter, nil)
			a := h.create(t, "runtime-context-"+decision, nil)
			rcOwner(t, a, systemprompt.PromptContext{Name: "directory", Required: true, Text: "Current working directory: /workspace."})
			if _, err := coreagent.OnPreStep(h.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
				if decision == "reject" {
					return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
				}
				return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
			}); err != nil {
				t.Fatal(err)
			}
			send(t, a, "do not admit")
			waitIdle(t, a)
			if len(adapter.Requests()) != 0 {
				t.Fatalf("requests %d", len(adapter.Requests()))
			}
			if got := len(eventsOf(a.Session(), session.EventUserMessage)); got != 0 {
				t.Fatalf("user messages %d", got)
			}
			if got := len(eventsOf(a.Session(), session.EventStepStart)); got != 0 {
				t.Fatalf("step/start %d", got)
			}
		})
	}
}

// "clears compacted runtime context after the active set becomes empty".
func TestLoopClearsCompactedContextWhenTheActiveSetIsEmpty(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-runtime-context-compacted-clear", nil)
	disposer := rcOwner(t, a, systemprompt.PromptContext{Name: "policy", Text: "Mode: read-only."})
	send(t, a, "first")
	waitIdle(t, a)
	contexts := runtimeContextEvents(a.Session())
	if len(contexts) != 1 {
		t.Fatalf("contexts %d", len(contexts))
	}
	if _, err := a.Session().Append(session.EventUserMessage, summaryMessage("summary retaining old mode: read-only"),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(contexts[0].Seq, contexts[0].Seq), SourceEventSeqs: []session.SessionSeq{contexts[0].Seq}}); err != nil {
		t.Fatal(err)
	}
	disposer.Dispose()
	send(t, a, "after compaction")
	waitIdle(t, a)
	var clearing *llm.Message
	for _, message := range adapter.Requests()[1].Messages {
		if message.Role == llm.RoleUser && message.Source.Kind == SourceRuntimeContext {
			copied := message
			clearing = &copied
		}
	}
	if clearing == nil || clearing.Content[0].Text != rcClearedText {
		t.Fatalf("clearing context %+v", clearing)
	}
}

// "does not clear runtime context after an unrelated replacement".
func TestLoopDoesNotClearContextAfterAnUnrelatedReplacement(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-runtime-context-unrelated-compaction", nil)
	original, err := a.Session().Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("old context")}, llm.MessageSource{Kind: "test-context"}), appendIntent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Session().Append(session.EventUserMessage, summaryMessage("compacted summary"),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(original.Seq, original.Seq), SourceEventSeqs: []session.SessionSeq{original.Seq}}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "after compaction")
	waitIdle(t, a)
	if requestHasRuntimeContext(adapter.Requests()[0], "") {
		t.Fatal("an unrelated replacement emitted runtime context")
	}
}

// "replaces a malformed retained runtime-context message with the current
// complete snapshot".
func TestLoopReplacesAMalformedRetainedContextMessage(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-runtime-context-malformed", nil)
	rcOwner(t, a, systemprompt.PromptContext{Name: "policy", Text: "Mode: read-only."})
	if _, err := a.Session().Append(session.EventUserMessage, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("broken"), llm.TextBlock("snapshot")},
		llm.MessageSource{Kind: SourceRuntimeContext}), appendIntent); err != nil {
		t.Fatal(err)
	}
	send(t, a, "repair context")
	waitIdle(t, a)
	contexts := runtimeContextEvents(a.Session())
	if len(contexts) != 2 {
		t.Fatalf("contexts %d", len(contexts))
	}
	repaired := decode[llm.Message](t, contexts[1])
	if got, want := repaired.Content[0].Text, renderedRuntimeContextReplacing("Mode: read-only."); got != want {
		t.Fatalf("repaired %q", got)
	}
}

// "records exact replay chunks inside the durable assistant message".
func TestLoopRecordsExactReplayChunks(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("abc"))), nil)
	a := h.create(t, "a1", nil)
	send(t, a, "hi")
	waitIdle(t, a)
	message := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(message) != 1 {
		t.Fatalf("assistant messages %d", len(message))
	}
	data := decode[session.AssistantMessageData](t, message[0])
	expanded, err := llm.ExpandAssistantStream(data.Stream)
	if err != nil {
		t.Fatal(err)
	}
	// block-start + 3 deltas + block-end + usage + finish
	if len(expanded) != 7 {
		t.Fatalf("chunks %d", len(expanded))
	}
	var text strings.Builder
	for _, member := range expanded {
		if member.Chunk.Type == llm.ChunkTextDelta {
			text.WriteString(member.Chunk.Text)
		}
	}
	if text.String() != "abc" {
		t.Fatalf("deltas %q", text.String())
	}
}

// "starts idle steering synchronously and enters later steering at the next
// step".
func TestLoopStartsIdleSteeringSynchronously(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first")), chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if err := a.Steer(userMessage("first idle steer")); err != nil {
		t.Fatal(err)
	}
	// DSH's driver runs the turn opening inline; Go's driver owns its own
	// goroutine (deviation 2), so the turn opens asynchronously and both
	// observations are polled instead of read synchronously.
	waitFor(t, "the steered turn", func() bool {
		return len(eventsOf(a.Session(), session.EventTurnStart)) == 1
	})
	if got := len(eventsOf(a.Session(), session.EventTurnStart)); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
	if err := a.Steer(userMessage("second idle steer")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	// Deviation 17: a burst may span several driver runs, so the second steer
	// can open its own turn; no steer is lost and the first request never sees
	// the later one.
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"first idle steer", "second idle steer"}) {
		t.Fatalf("texts %v", got)
	}
	requests := adapter.Requests()
	if len(requests) < 2 {
		t.Fatalf("requests %d", len(requests))
	}
	if !strings.Contains(string(flatJSON(t, requests[0].Messages)), "first idle steer") ||
		strings.Contains(string(flatJSON(t, requests[0].Messages)), "second idle steer") {
		t.Fatalf("first request %s", flatJSON(t, requests[0].Messages))
	}
	if !slices.ContainsFunc(requests[1:], func(request *llm.GenerateOptions) bool {
		return strings.Contains(string(flatJSON(t, request.Messages)), "second idle steer")
	}) {
		t.Fatalf("no later request saw the second steer")
	}
}

// flatJSON encodes messages for containment checks.
func flatJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// "stops after a throwing pre-step listener and retains later steering until a
// wakeup".
func TestLoopStopsAfterAThrowingPreStepAndRetainsSteering(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("recovered")), chunksEntry(textResponse("resumed")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "failed-steering", nil)
	var once sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		var failure error
		once.Do(func() {
			failure = errors.New("pre-step failed")
			if err := p.Agent.Steer(userMessage("pending steering")); err != nil {
				t.Error(err)
			}
		})
		if failure != nil {
			return coreagent.PreStepDecision{}, failure
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "prompt")
	waitIdle(t, a)
	// Deviation 15: the failed turn start re-drives queued input (Go latches
	// the wake), so the steering plus the returned prompt are served at once
	// instead of waiting for a later wakeup.
	requests := adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests %d", len(requests))
	}
	flat := string(flatJSON(t, requests[0].Messages))
	if !strings.Contains(flat, "pending steering") || !strings.Contains(flat, "prompt") {
		t.Fatalf("replayed request %s", flat)
	}
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"pending steering", "prompt"}) {
		t.Fatalf("texts %v", got)
	}
	if len(eventsOf(a.Session(), session.EventTurnStart)) == 0 {
		t.Fatalf("turn/start %d", len(eventsOf(a.Session(), session.EventTurnStart)))
	}

	send(t, a, "resume")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"pending steering", "prompt", "resume"}) {
		t.Fatalf("texts %v", got)
	}
}

// "rejects non-JSON context before it enters the active tool-batch FIFO".
//
// DSH's `bigint` source field stands in for any value JSON cannot represent;
// Go uses a source whose raw form is not valid JSON.
func TestLoopRejectsNonJSONContextBeforeTheToolBatchFIFO(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "invalid-injector", map[string]any{}, "calling")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	var a *ReactLoopAgent
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "invalid-injector", Description: "attempts an invalid context injection",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) {
			invalid := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("invalid")},
				llm.MessageSource{Kind: "test", Raw: json.RawMessage(`{"kind":"test","bigint":1n}`)})
			if err := a.Inject(invalid); err != nil {
				if !strings.Contains(err.Error(), "losslessly JSON-serializable") {
					return "", err
				}
				return "rejected invalid context", nil
			}
			return "", errors.New("an unserializable context was accepted")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	a = h.create(t, "invalid-context", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("reason %+v", reason)
	}
	for _, event := range eventsOf(a.Session(), session.EventUserMessage) {
		var message llm.Message
		if err := event.DecodeData(&message); err == nil && message.Source.Kind == "test" {
			t.Fatalf("an invalid context entered the log: %v", eventTypes(a.Session()))
		}
	}
}

// "appends an empty completion anchor for a max-tokens step with no usage".
func TestLoopAppendsAnAnchorForAMaxTokensStepWithoutUsage(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "echo", `{"text":"x"}`)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks)), nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndMaxTokens {
		t.Fatalf("reason %+v", reason)
	}
	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("assistant messages %d", len(messages))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if data.Turn != 1 || data.Step != 1 || len(data.Message.Content) != 0 {
		t.Fatalf("message %+v", data)
	}
	if len(messages[0].SourceEventSeqs) != 0 {
		t.Fatalf("anchor seqs %v", messages[0].SourceEventSeqs)
	}
	if len(data.Stream) == 0 {
		t.Fatal("the anchor carries no replay stream")
	}
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"go"}) {
		t.Fatalf("texts %v", got)
	}
}

// "appends an empty completion anchor for a normal stop with no usage".
func TestLoopAppendsAnAnchorForANormalStopWithoutUsage(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry([]llm.StreamChunk{
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	})), nil)
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("reason %+v", reason)
	}
	messages := eventsOf(a.Session(), session.EventAssistantMessage)
	if len(messages) != 1 {
		t.Fatalf("assistant messages %d", len(messages))
	}
	data := decode[session.AssistantMessageData](t, messages[0])
	if len(data.Message.Content) != 0 || len(messages[0].SourceEventSeqs) != 0 {
		t.Fatalf("anchor %+v", data)
	}
	if len(data.Stream) != 1 {
		t.Fatalf("stream %d", len(data.Stream))
	}
}

// "keeps safe max-tokens assistant content while dropping truncated tool
// calls".
func TestLoopKeepsSafeMaxTokensContentAndDropsTruncatedCalls(t *testing.T) {
	callID := llm.ToolCallID("c1")
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "partial text"),
		llm.BlockEndChunk(0, llm.TextBlock("partial text")),
		llm.BlockStartChunk(1, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(1, callID, ptr("echo"), `{"text"`),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, &llm.ReplayEnvelope{
			Response: json.RawMessage(`{"responseId":"resp-1"}`),
			Blocks:   []json.RawMessage{json.RawMessage(`"text-meta"`), json.RawMessage(`"tool-meta"`)},
		}),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("continued"))), nil)
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	send(t, a, "continue")
	waitIdle(t, a)
	if got := len(eventsOf(a.Session(), session.EventToolCall)); got != 0 {
		t.Fatalf("tool calls %d", got)
	}
	requests := adapterRequests(t, h)
	if len(requests) != 2 {
		t.Fatalf("requests %d", len(requests))
	}
	var truncated *llm.Message
	for index := range requests[1].Messages {
		if requests[1].Messages[index].Role == llm.RoleAssistant {
			truncated = &requests[1].Messages[index]
		}
	}
	if truncated == nil || len(truncated.Source.ReplayState) == 0 {
		t.Fatalf("replayed assistant %+v", truncated)
	}
	// The truncated tool call's block metadata is pruned in step with the
	// dropped call.
	if got := string(truncated.Source.ReplayState); !strings.Contains(got, "text-meta") || strings.Contains(got, "tool-meta") {
		t.Fatalf("replay state %s", got)
	}
}

func ptr[T any](value T) *T { return &value }

func adapterRequests(t *testing.T, h *harness) []*llm.GenerateOptions {
	t.Helper()
	return h.adapter.Requests()
}

// "contains a step/end observer failure without changing continuation".
func TestLoopContainsAStepEndObserverFailure(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "x"}, "")),
		chunksEntry(textResponse("continued after tool call")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	var once sync.Once
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventStepEnd {
			once.Do(func() { panic("bad step/end listener") })
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("reason %+v", reason)
	}
}

// "contains a reentrant send attempted during durable inbox publication".
func TestLoopContainsAReentrantSendDuringInboxPublication(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var nested bool
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type != coreagent.EventInboxSpliced || nested {
			return
		}
		nested = true
		data := decode[coreagent.InboxSplicedData](t, event)
		if len(data.Inserted) == 0 {
			return
		}
		_ = a.Followup(userMessage("queued listener message"))
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "outer message")
	waitIdle(t, a)
	if got := len(eventsOf(a.Session(), session.EventTurnStart)); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"outer message"}) {
		t.Fatalf("texts %v", got)
	}
}

// "preserves independent turn sources across an adjacent microtask send".
func TestLoopPreservesIndependentTurnSourcesAcrossAMicrotaskSend(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first")), chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if err := a.Followup(userMessage("user message")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if err := a.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("plugin message")}, llm.MessageSource{Kind: "test"})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	if got := len(eventsOf(a.Session(), session.EventTurnStart)); got != 2 {
		t.Fatalf("turn/start %d", got)
	}
	var sources []string
	for _, event := range userSourceEventsAll(a.Session()) {
		sources = append(sources, event)
	}
	if !slices.Equal(sources, []string{llm.SourceUser, "test"}) {
		t.Fatalf("sources %v", sources)
	}
}

// userSourceEventsAll are every user message's source kind, in log order.
func userSourceEventsAll(s *session.Session) []string {
	var out []string
	for _, event := range eventsOf(s, session.EventUserMessage) {
		var message llm.Message
		if err := event.DecodeData(&message); err != nil {
			continue
		}
		out = append(out, message.Source.Kind)
	}
	return out
}

// "keeps a session-listener send after dequeue in the following turn".
func TestLoopKeepsASessionListenerSendAfterDequeue(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first")), chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var turns []int
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventTurnStart {
			turns = append(turns, decode[session.TurnStartData](t, event).Turn)
		}
	}); err != nil {
		t.Fatal(err)
	}
	var queued bool
	if _, err := session.OnEvent(h.root, func(_ *session.Session, event session.SessionEvent) {
		if event.Type == session.EventAssistantMessage && !queued {
			queued = true
			go func() { _ = a.Followup(userMessage("second message")) }()
		}
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first message")
	waitIdle(t, a)
	waitFor(t, "the second turn", func() bool { return len(adapter.Requests()) == 2 })
	waitIdle(t, a)
	if !slices.Equal(turns, []int{1, 2}) {
		t.Fatalf("turns %v", turns)
	}
	requests := adapter.Requests()
	if len(requests) != 2 || !strings.Contains(string(flatJSON(t, requests[1].Messages)), "second message") {
		t.Fatalf("requests %d", len(requests))
	}
}

// "keeps a model-adapter callback send in the following turn".
func TestLoopKeepsAModelAdapterCallbackSend(t *testing.T) {
	var agentRef *ReactLoopAgent
	adapter := newMockAdapter(scriptEntry{compute: func(*llm.GenerateOptions) []llm.StreamChunk {
		if agentRef == nil {
			t.Error("model callback ran before agent setup")
			return textResponse("first")
		}
		if err := agentRef.Followup(userMessage("model callback message")); err != nil {
			t.Error(err)
		}
		return textResponse("first")
	}}, chunksEntry(textResponse("second")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	agentRef = a
	send(t, a, "outer message")
	waitIdle(t, a)
	waitFor(t, "the callback turn", func() bool { return len(adapter.Requests()) == 2 })
	waitIdle(t, a)
	if got := len(eventsOf(a.Session(), session.EventTurnStart)); got != 2 {
		t.Fatalf("turn/start %d", got)
	}
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"outer message", "model callback message"}) {
		t.Fatalf("texts %v", got)
	}
}
