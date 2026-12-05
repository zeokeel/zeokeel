// Port of DSH packages/core/agent-loop/tests/coverage-edges.spec.ts.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func TestCoverageEdgesPassesThroughMalformedToolArguments(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "echo", "not json")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("done"))), nil)
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "echo", Description: "echo tool",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("input", tools.ValueSchemaSpec{Type: "string"})},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(args map[string]any, _ *tools.ToolExecution) (string, error) { return "ok", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "use tool")
	waitIdle(t, a)

	calls := eventsOf(a.Session(), session.EventToolCall)
	if len(calls) != 1 {
		t.Fatalf("tool/call = %d", len(calls))
	}
	if arguments := getDataString(t, calls[0].Data, "arguments"); arguments != "not json" {
		t.Fatalf("arguments = %q", arguments)
	}
	if len(eventsOf(a.Session(), session.EventToolResult)) == 0 {
		t.Fatal("the loop must produce a tool result")
	}
	// The loop settled without crashing: the next text turn completed.
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end %+v", reason)
	}
}

func TestCoverageEdgesUsesAnEmptyObjectForEmptyArguments(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "noarg", "")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("done"))), nil)
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "noarg", Description: "no-arg tool",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) { return "ran with empty args", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "use tool")
	waitIdle(t, a)
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("tool/result = %d", len(results))
	}
	if decode[session.ToolResultData](t, results[0]).Message.IsError != nil && *decode[session.ToolResultData](t, results[0]).Message.IsError {
		t.Fatalf("empty arguments must be accepted: %+v", decode[session.ToolResultData](t, results[0]).Message)
	}
}

func TestCoverageEdgesPreservesACommitVetoFailure(t *testing.T) {
	// The queued second item is processed by the next driver run (Go latches
	// the wake; DSH drops it and strands both items — PARITY deviation).
	adapter := newMockAdapter(chunksEntry(textResponse("ok")), chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	vetoed := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventTurnStart && !vetoed {
			vetoed = true
			return errors.New("naked string error")
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
	var failures []error
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		if p.Agent == coreagent.Agent(a) {
			mu.Lock()
			failures = append(failures, p.Error)
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "fails before turn start")
	send(t, a, "survives as the next item")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, failure := range failures {
		if failure.Error() == "naked string error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("agent/error = %v", failures)
	}
	// The refused turn left no boundary events; the queued input was still
	// admitted afterwards.
	starts := eventsOf(a.Session(), session.EventTurnStart)
	if len(starts) != 2 {
		t.Fatalf("turn starts = %d (%v)", len(starts), eventTypes(a.Session()))
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", a.Status())
	}
}

// objectThrownError models DSH's non-Error throw `{code: 500}`: Go errors are
// values, so the portable form is an error whose durable rendering is
// `[object Object]`.
type objectThrownError struct{}

func (objectThrownError) Error() string { return "[object Object]" }

func TestCoverageEdgesRendersACodedFailure(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("turn 1")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	threw := false
	if _, err := coreagent.OnRequest(h.root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		if !threw {
			threw = true
			return llm.LlmCallConfig{}, llm.NewLlmError("server overloaded", "RATE_LIMIT", nil)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	ends := eventsOf(a.Session(), session.EventTurnEnd)
	if len(ends) == 0 {
		t.Fatal("no turn/end")
	}
	reason := decode[session.TurnEndData](t, ends[len(ends)-1]).Reason
	if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Code != "RATE_LIMIT" || reason.Error.Message != "server overloaded" {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesRendersANonErrorThrow(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("irrelevant")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	threw := false
	if _, err := coreagent.OnRequest(h.root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		if !threw {
			threw = true
			return llm.LlmCallConfig{}, objectThrownError{}
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Message != "[object Object]" {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesDisposeDuringStreamingReportsDisposed(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	h := newHarness(t, adapter, nil)
	a := h.create(t, "scoped", nil)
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
	// Wait until the request is streaming, then dispose the owning fiber.
	<-adapter.streaming
	if err := h.loop.ctx.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, reason := range reasons {
		if reason.Kind == session.TurnEndAborted && reason.Reason != nil && reason.Reason.Kind == "disposed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reasons = %+v", reasons)
	}
}

func TestCoverageEdgesForwardsAToolFailureIdentity(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "boom", "{}")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("done"))), nil)
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "boom", Description: "always fails",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) {
			return "", dsherror.New("exploded", "BOOM", nil)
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
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("tool/result = %d", len(results))
	}
	data := decode[session.ToolResultData](t, results[0])
	if data.Message.IsError == nil || !*data.Message.IsError {
		t.Fatal("the tool result must be an error")
	}
	if data.Error == nil || data.Error.Name != "HarnessError" || data.Error.Code != "BOOM" {
		t.Fatalf("error identity = %+v", data.Error)
	}
}

func TestCoverageEdgesIgnoresARetryReturnedAfterAbort(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(errorResponse("RATE_LIMIT", "busy")), chunksEntry(textResponse("never used")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "retry-after-cancel", nil)
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, payload coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		_ = payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if ends := eventsOf(a.Session(), session.EventTurnEnd); len(ends) != 1 {
		t.Fatalf("turn ends = %d", len(ends))
	}
}

func TestCoverageEdgesKeepsTheTerminalAbortWhenRecoveryRacedCancellation(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(errorResponse("RATE_LIMIT", "busy")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "retry-raced", nil)
	if _, err := coreagent.OnRequestError(h.root, func(c context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		if _, err := next(); err != nil {
			return nil, err
		}
		_ = payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		if c.Err() == nil {
			t.Error("the recovery signal must be aborted")
		}
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndAborted {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesDoesNotOfferAVetoedSettlementToRecovery(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("will be vetoed")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "stream-no-facts", nil)
	recoveries := 0
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, _ coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		recoveries++
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	vetoed := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventAssistantMessage && !vetoed {
			vetoed = true
			return errors.New("reject the first chunk")
		}
		return nil
	})
	defer remove()
	send(t, a, "go")
	waitIdle(t, a)
	if recoveries != 0 {
		t.Fatalf("recoveries = %d", recoveries)
	}
	reason := lastTurnEnd(t, a.Session())
	if reason.Kind != session.TurnEndError {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesWhenIdleResolvesWhenTheAwaitedRunFails(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("unused")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "whenidle-reject", nil)
	rejected := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventTurnStart && !rejected {
			rejected = true
			return errors.New("veto turn start while a waiter is pending")
		}
		return nil
	})
	defer remove()
	send(t, a, "go")
	waitIdle(t, a)
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", a.Status())
	}
}

func TestCoverageEdgesPublishesTerminalStatusWhenStepCloseIsPersistentlyRejected(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("will not close")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "stepend-double-veto", nil)
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventStepEnd {
			return errors.New("step close permanently rejected")
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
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
	send(t, a, "go")
	waitIdle(t, a)
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", a.Status())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(statuses) != 2 || statuses[0] != coreagent.StatusRunning || statuses[1] != coreagent.StatusIdle {
		t.Fatalf("statuses = %v", statuses)
	}
}

func TestCoverageEdgesRecordsPresentationMeta(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("c1", "meta-tool", "{}")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks), chunksEntry(textResponse("done"))), nil)
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: "meta-tool", Description: "carries presentation meta", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "string"},
			Render: func(_ json.RawMessage, raw json.RawMessage) ([]llm.ContentBlock, error) {
				var value string
				_ = json.Unmarshal(raw, &value)
				return []llm.ContentBlock{llm.TextBlock(value)}, nil
			},
			PresentationMeta: func(_ json.RawMessage, _ json.RawMessage) (any, error) {
				return map[string]any{"presentation": "diff-card"}, nil
			},
		},
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) { return "ran", nil },
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "tool-meta", nil)
	send(t, a, "go")
	waitIdle(t, a)
	results := eventsOf(a.Session(), session.EventToolResult)
	if len(results) != 1 {
		t.Fatalf("tool/result = %d", len(results))
	}
	data := decode[session.ToolResultData](t, results[0])
	if len(data.Meta) == 0 || !strings.Contains(string(data.Meta), `"presentation":"diff-card"`) {
		t.Fatalf("meta = %s", data.Meta)
	}
}

func TestCoverageEdgesContainsARejectedTurnEnd(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "turnend-veto", nil)
	vetoed := false
	remove := a.Session().AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type == session.EventTurnEnd && !vetoed {
			vetoed = true
			return errors.New("reject turn end")
		}
		return nil
	})
	defer remove()
	var mu sync.Mutex
	var failures []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		if p.Agent == coreagent.Agent(a) {
			mu.Lock()
			failures = append(failures, p.Error.Error())
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, failure := range failures {
		if strings.Contains(failure, "reject turn end") {
			found = true
		}
	}
	if !found {
		t.Fatalf("agent/error = %v", failures)
	}
	if a.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", a.Status())
	}
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
}

func TestCoverageEdgesLeavesTheTurnTerminalWithoutARetryAction(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(errorResponse("SERVICE_UNAVAILABLE", "down")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "recovery-no-retry", nil)
	recoveries := 0
	if _, err := coreagent.OnRequestError(h.root, func(_ context.Context, _ coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		recoveries++
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if recoveries != 1 {
		t.Fatalf("recoveries = %d", recoveries)
	}
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndError {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesClosesTheTurnAsBlockedWhenTheNextStepIsRejected(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("first step")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "reject-next-step", nil)
	proposals := 0
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		proposals++
		if proposals == 2 {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnTurnStopping(h.root, func(_ context.Context, payload coreagent.TurnStoppingPayload) error {
		return payload.Agent.Inject(userMessage("do not enter the next step"))
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	if proposals != 2 {
		t.Fatalf("proposals = %d", proposals)
	}
	if got := len(adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndBlocked {
		t.Fatalf("reason = %+v", reason)
	}
}

func TestCoverageEdgesKeepsTheStepBoundaryBalancedWhenFailureClosesIt(t *testing.T) {
	chunks := []llm.StreamChunk{
		llm.UsageChunk(llm.TokenUsage{InputTokens: 1, OutputTokens: 0}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{Message: "empty", Code: "EMPTY_RESPONSE"}}, nil),
	}
	h := newHarness(t, newMockAdapter(chunksEntry(chunks)), nil)
	a := h.create(t, "finish-after-close", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(eventsOf(a.Session(), session.EventStepEnd)); got != 1 {
		t.Fatalf("step/end = %d", got)
	}
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndError {
		t.Fatalf("reason = %+v", reason)
	}
}

func getDataString(t *testing.T, data any, key string) string {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(encoded, &record); err != nil {
		t.Fatal(err)
	}
	value, _ := record[key].(string)
	return value
}
