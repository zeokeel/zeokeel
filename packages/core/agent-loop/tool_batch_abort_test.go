// Port of DSH packages/core/agent-loop/tests/contract-regressions.spec.ts
// describe "abort during tool execution ends the turn": a tool batch that
// aborts mid-flight parks the result context it already finalized, records
// the results it produced, and never opens another turn on its own.

package agentloop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// sourceMessage is a user-shaped message with a non-`user` source (the
// fixtures' `{source: {kind: 'test'}}`).
func sourceMessage(text, source string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: source})
}

// batchTool defines a tool whose body runs `run` and returns `result`.
func batchTool(t *testing.T, name, result string, run func(exec *tools.ToolExecution) error) *tools.ToolDefinition {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name:        name,
		Description: name,
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			if run != nil {
				if err := run(exec); err != nil {
					return "", err
				}
			}
			return result, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func registerBatchTool(t *testing.T, h *harness, tool *tools.ToolDefinition) {
	t.Helper()
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
}

// acceptWithContexts installs a `tools/post-execute` listener that accepts
// every result, adding one context per accepted call for `only` (all calls
// when empty).
func acceptWithContexts(t *testing.T, h *harness, only llm.ToolCallID, texts ...string) {
	t.Helper()
	disposer, err := tools.OnPostExecute(h.root, func(
		_ context.Context,
		exec *tools.ToolExecution,
		_ tools.ToolExecutionResult,
		_ func() (tools.PostToolDecision, error),
	) (tools.PostToolDecision, error) {
		if only != "" && exec.CallID != only {
			return tools.AcceptDecision(), nil
		}
		contexts := make([]llm.Message, 0, len(texts))
		for _, text := range texts {
			contexts = append(contexts, sourceMessage(text, "test"))
		}
		return tools.PostToolDecision{Kind: tools.DecisionAccept, AdditionalContexts: contexts}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
}

// batchVisibleTypes is the spec's event filter: tool results, non-user
// messages, and the step/turn boundaries.
func batchVisibleTypes(t *testing.T, s *session.Session) []string {
	t.Helper()
	var types []string
	for _, event := range s.Events() {
		switch event.Type {
		case session.EventToolResult, session.EventStepEnd, session.EventTurnEnd:
			types = append(types, event.Type)
		case session.EventUserMessage:
			message := decode[llm.Message](t, event)
			if message.Source.Kind != llm.SourceUser {
				types = append(types, event.Type)
			}
		}
	}
	return types
}

// nonUserMessageTexts returns the text of every non-user user/message event in
// order, one slice per message (DSH `event.data.content`).
func nonUserMessageTexts(t *testing.T, s *session.Session) [][]string {
	t.Helper()
	var out [][]string
	for _, event := range eventsOf(s, session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		if message.Source.Kind == llm.SourceUser {
			continue
		}
		var texts []string
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				texts = append(texts, block.Text)
			}
		}
		out = append(out, texts)
	}
	return out
}

// inboxTexts returns the text of every message in an inbox queue.
func inboxTexts(messages []llm.Message) []string {
	var texts []string
	for index := range messages {
		var b strings.Builder
		for _, block := range messages[index].Content {
			if block.Type == llm.BlockText {
				b.WriteString(block.Text)
			}
		}
		texts = append(texts, b.String())
	}
	return texts
}

// lastNextStepSplice returns the messages of the last `next-step`
// `agent/inbox/spliced` event.
func lastNextStepSplice(t *testing.T, s *session.Session) []string {
	t.Helper()
	var last []string
	for _, event := range eventsOf(s, coreagent.EventInboxSpliced) {
		data := decode[coreagent.InboxSplicedData](t, event)
		if data.Target != coreagent.NextStep {
			continue
		}
		last = inboxTexts(data.Inserted)
	}
	return last
}

// requestText joins every text block of a recorded request, the equivalent of
// the spec's `JSON.stringify(request.messages)` containment check.
func requestText(request *llm.GenerateOptions) string {
	var b strings.Builder
	for _, message := range request.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				b.WriteString(block.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// watchNextIdle subscribes to the next `idle` status of one agent (DSH
// `waitForIdle`) and returns the await: subscribing first is what makes the
// wait cover a transition the caller is about to cause.
func watchNextIdle(t *testing.T, h *harness, a coreagent.Agent) func() {
	t.Helper()
	idle := make(chan struct{})
	var once sync.Once
	disposer, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent == a && p.Status == coreagent.StatusIdle {
			once.Do(func() { close(idle) })
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		defer disposer.Dispose()
		select {
		case <-idle:
		case <-time.After(10 * time.Second):
			t.Fatal("agent did not become idle")
		}
	}
}

func TestToolBatchParksContextFinalizedAfterAToolStepAbort(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "aborter", map[string]any{}, "")),
		chunksEntry(textResponse("after wake")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-abort-injection", nil)
	registerBatchTool(t, h, batchTool(t, "aborter", "done", func(*tools.ToolExecution) error {
		if err := a.Inject(sourceMessage("accepted before abort", "test")); err != nil {
			return err
		}
		return a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	}))
	acceptWithContexts(t, h, "", "accepted result context after abort")

	send(t, a, "go")
	waitIdle(t, a)

	want := []string{session.EventToolResult, session.EventStepEnd, session.EventTurnEnd}
	if got := batchVisibleTypes(t, a.Session()); !equalStrings(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if got := inboxTexts(a.Inbox().NextStep()); !equalStrings(got, []string{"accepted result context after abort"}) {
		t.Fatalf("next-step = %v", got)
	}

	waitForNextIdle := watchNextIdle(t, h, a)
	send(t, a, "wake")
	waitForNextIdle()

	got := nonUserMessageTexts(t, a.Session())
	if len(got) != 1 || !equalStrings(got[0], []string{"accepted result context after abort"}) {
		t.Fatalf("non-user messages = %v", got)
	}
}

func TestToolBatchRecordsPostToolContextWhenALaterCallAborts(t *testing.T) {
	adapter := newMockAdapter(chunksEntry([]llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "first", "{}")),
		llm.BlockStartChunk(1, llm.BlockToolCall),
		llm.BlockEndChunk(1, llm.ToolCallBlock("c2", "aborter", "{}")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-later-abort-context", nil)
	registerBatchTool(t, h, batchTool(t, "first", "first done", nil))
	registerBatchTool(t, h, batchTool(t, "aborter", "aborted", func(*tools.ToolExecution) error {
		return a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	}))
	acceptWithContexts(t, h, "c1", "accepted after first result")

	send(t, a, "go")
	waitIdle(t, a)

	want := []string{session.EventToolResult, session.EventToolResult, session.EventStepEnd, session.EventTurnEnd}
	if got := batchVisibleTypes(t, a.Session()); !equalStrings(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	// The accepted context never enters the durable log: the batch aborted.
	if got := nonUserMessageTexts(t, a.Session()); len(got) != 0 {
		t.Fatalf("non-user messages = %v", got)
	}
}

func TestToolBatchClosesAnEmptyAdmittedBatchAsATurnWithoutAStep(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("must not run")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-empty-batch", nil)
	if _, err := coreagent.OnPreStep(h.root, func(
		_ context.Context,
		payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error),
	) (coreagent.PreStepDecision, error) {
		if payload.Agent != coreagent.Agent(a) {
			return next()
		}
		return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests = %d", got)
	}
	var types []string
	for _, event := range a.Session().Events() {
		switch event.Type {
		case session.EventTurnStart, session.EventStepStart, session.EventTurnEnd:
			types = append(types, event.Type)
		}
	}
	if want := []string{session.EventTurnStart, session.EventTurnEnd}; !equalStrings(types, want) {
		t.Fatalf("boundaries = %v, want %v", types, want)
	}
	ends := eventsOf(a.Session(), session.EventTurnEnd)
	if len(ends) != 1 {
		t.Fatalf("turn/end = %d", len(ends))
	}
	data := decode[session.TurnEndData](t, ends[0])
	if data.Turn != 1 || data.Reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn/end = %+v", data)
	}
	if got := len(a.Inbox().NextTurn()); got != 0 {
		t.Fatalf("next-turn = %d", got)
	}
}

// disposableOwner is a bare plugin providing a disposable owner context.
type disposableOwner struct{ name string }

func (p disposableOwner) Name() string                              { return "@test/owner-" + p.name }
func (disposableOwner) Activate(cordis.Context, cordis.Value) error { return nil }

func TestToolBatchParksResultContextAfterDisposalWithoutOpeningATurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(toolCallResponse("c1", "waiter", map[string]any{}, "")))
	h := newHarness(t, adapter, nil)
	owner, err := h.root.Plugin(disposableOwner{"batch-disposal"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := owner.Context()
	if !ok {
		t.Fatal("owner context missing")
	}
	handle, err := h.loop.CreateAgent(ownerCtx, coreagent.CreateAgentOptions{
		SessionID:    "a-dispose-injection",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := handle.Agent
	started := make(chan struct{})
	var once sync.Once
	registerBatchTool(t, h, batchTool(t, "waiter", "done", func(exec *tools.ToolExecution) error {
		if err := a.Inject(sourceMessage("accepted before disposal", "test")); err != nil {
			return err
		}
		once.Do(func() { close(started) })
		if exec.Signal == nil {
			return errString("tool execution signal is missing")
		}
		<-exec.Signal.Done()
		return nil
	}))
	acceptWithContexts(t, h, "", "accepted result context during disposal")

	send(t, a, "go")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool body never started")
	}
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}

	if got := nonUserMessageTexts(t, a.Session()); len(got) != 0 {
		t.Fatalf("non-user messages = %v", got)
	}
	if got := lastNextStepSplice(t, a.Session()); !equalStrings(got, []string{"accepted result context during disposal"}) {
		t.Fatalf("last next-step splice = %v", got)
	}
	if got := len(eventsOf(a.Session(), session.EventTurnStart)); got != 1 {
		t.Fatalf("turn/start = %d", got)
	}
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndAborted || reason.Reason == nil || reason.Reason.Kind != "disposed" {
		t.Fatalf("turn/end reason = %+v", reason)
	}
}

func TestToolBatchLimitsInjectionDeferralToTheCurrentToolBatch(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry([]llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockToolCall),
			llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "aborter", "{}")),
			llm.BlockStartChunk(1, llm.BlockToolCall),
			llm.BlockEndChunk(1, llm.ToolCallBlock("c2", "second", "{}")),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
		}),
		chunksEntry(textResponse("later turn")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a-historical-tool-pair", nil)
	secondRan := false
	registerBatchTool(t, h, batchTool(t, "aborter", "done", func(*tools.ToolExecution) error {
		return a.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
	}))
	registerBatchTool(t, h, batchTool(t, "second", "must not run", func(*tools.ToolExecution) error {
		secondRan = true
		return nil
	}))

	send(t, a, "leave an unmatched historical call")
	waitIdle(t, a)
	if secondRan {
		t.Fatal("the sibling of an aborting call must not run")
	}

	var once sync.Once
	if _, err := coreagent.OnPreStep(h.root, func(
		_ context.Context,
		payload coreagent.PreStepPayload,
		next func() (coreagent.PreStepDecision, error),
	) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		if payload.Agent != coreagent.Agent(a) || payload.Turn != 2 || decision.Kind != coreagent.DecisionEnter {
			return decision, nil
		}
		once.Do(func() {
			decision.Messages = append(decision.Messages, sourceMessage("new turn context", "test"))
		})
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "start a text-only turn")
	waitIdle(t, a)

	got := nonUserMessageTexts(t, a.Session())
	if len(got) == 0 || !equalStrings(got[0], []string{"new turn context"}) {
		t.Fatalf("non-user messages = %v", got)
	}
	requests := adapter.Requests()
	if len(requests) < 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if text := requestText(requests[1]); !strings.Contains(text, "new turn context") {
		t.Fatalf("second request missing the new turn context:\n%s", text)
	}
}

// equalStrings reports whether two string slices are element-wise equal.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
