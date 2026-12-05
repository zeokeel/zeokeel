// Port of DSH packages/core/agent-loop/tests/request-reconstruction.spec.ts
// (the request-stability and request/context capacity-record areas).

package agentloop

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func encodedMessages(t *testing.T, messages []llm.Message) []string {
	t.Helper()
	out := make([]string, len(messages))
	for i, message := range messages {
		raw, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(raw)
	}
	return out
}

// expectPrefixExtension asserts previous is a strict value-prefix of current
// with the same tools (DSH `expectPrefixExtension`).
func expectPrefixExtension(t *testing.T, previous, current *llm.GenerateOptions) {
	t.Helper()
	previousMessages := encodedMessages(t, previous.Messages)
	currentMessages := encodedMessages(t, current.Messages)
	if len(currentMessages) <= len(previousMessages) {
		t.Fatalf("current request (%d messages) must extend the previous (%d)",
			len(currentMessages), len(previousMessages))
	}
	if !slices.Equal(currentMessages[:len(previousMessages)], previousMessages) {
		t.Fatalf("the previous request is not a prefix:\nprev=%v\ncurr=%v", previousMessages, currentMessages)
	}
	previousTools, _ := json.Marshal(previous.Tools)
	currentTools, _ := json.Marshal(current.Tools)
	if string(previousTools) != string(currentTools) {
		t.Fatalf("tools changed: %s -> %s", previousTools, currentTools)
	}
}

func requestHeaderReasons(t *testing.T, s *session.Session) []string {
	t.Helper()
	var reasons []string
	for _, event := range eventsOf(s, session.EventRequestHeader) {
		reasons = append(reasons, string(decode[session.RequestHeaderData](t, event).Reason))
	}
	return reasons
}

func TestRequestReconstructionEachStepAppendExtends(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "one"}, "first")),
		chunksEntry(toolCallResponse("c2", "echo", map[string]any{"text": "two"}, "second")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)

	requests := adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	expectPrefixExtension(t, requests[0], requests[1])
	expectPrefixExtension(t, requests[1], requests[2])
	for _, request := range requests {
		if request.Signal == nil {
			t.Fatal("every request needs a signal")
		}
	}
	if reasons := requestHeaderReasons(t, a.Session()); !slices.Equal(reasons, []string{"initial"}) {
		t.Fatalf("header reasons = %v", reasons)
	}
}

func TestRequestReconstructionLaterTurnAppendExtends(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second")
	waitIdle(t, a)

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	expectPrefixExtension(t, requests[0], requests[1])
	if reasons := requestHeaderReasons(t, a.Session()); !slices.Equal(reasons, []string{"initial"}) {
		t.Fatalf("header reasons = %v", reasons)
	}
}

func TestRequestReconstructionStartsASeriesOnlyWhenAsked(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || payload.Turn != 2 {
			return decision, err
		}
		decision.StartsRequestSeries = true
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second series")
	waitIdle(t, a)

	requests := adapter.Requests()
	expectPrefixExtension(t, requests[0], requests[1])
	if reasons := requestHeaderReasons(t, a.Session()); !slices.Equal(reasons, []string{"initial", "series"}) {
		t.Fatalf("header reasons = %v", reasons)
	}
}

func TestRequestReconstructionRetainsSeriesWithAHeaderChange(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || payload.Turn != 2 {
			return decision, err
		}
		decision.StartsRequestSeries = true
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnRequest(h.root, func(_ context.Context, payload coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		config, err := next()
		if err != nil || payload.Turn != 2 {
			return config, err
		}
		maxTokens := 1024
		config.MaxTokens = &maxTokens
		return config, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second series")
	waitIdle(t, a)

	expectPrefixExtension(t, adapter.Requests()[0], adapter.Requests()[1])
	headers := eventsOf(a.Session(), session.EventRequestHeader)
	if len(headers) != 2 {
		t.Fatalf("headers = %d", len(headers))
	}
	first := decode[session.RequestHeaderData](t, headers[0])
	second := decode[session.RequestHeaderData](t, headers[1])
	if first.Reason != session.HeaderInitial || first.StartsSeries {
		t.Fatalf("first header = %+v", first)
	}
	if second.Reason != session.HeaderChange || !second.StartsSeries {
		t.Fatalf("second header = %+v", second)
	}
}

func TestRequestReconstructionKeepsTheSeriesWhenAnOuterWrapperRebuilds(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	if _, err := coreagent.OnPreStepPrepend(h.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		decision.Messages = append(decision.Messages, userMessage("appended reference context"))
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || payload.Turn != 2 {
			return decision, err
		}
		decision.StartsRequestSeries = true
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second series")
	waitIdle(t, a)

	expectPrefixExtension(t, adapter.Requests()[0], adapter.Requests()[1])
	if reasons := requestHeaderReasons(t, a.Session()); !slices.Equal(reasons, []string{"initial", "series"}) {
		t.Fatalf("header reasons = %v", reasons)
	}
}

func TestRequestContextCapacityRecordsOncePerRoute(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("a")), chunksEntry(textResponse("b")))
	adapter.contextWindows = map[string]int{"mock": 128000}
	h := newHarness(t, adapter, nil)
	a := h.create(t, "capacity-dedup", nil)
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second")
	waitIdle(t, a)

	records := eventsOf(a.Session(), session.EventRequestContext)
	if len(records) != 1 {
		t.Fatalf("request/context = %d", len(records))
	}
	data := decode[session.RequestContext](t, records[0])
	if data.Provider != "mock" || data.Model != "mock" || data.ContextWindow == nil || *data.ContextWindow != 128000 {
		t.Fatalf("record = %+v", data)
	}
	if slices.Contains(a.Session().Surface().Nodes(), records[0].Seq) {
		t.Fatal("request/context is log-only and cannot be a surface node")
	}
}

func TestRequestContextRecordsASecondCapacityOnARouteChange(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("a")), chunksEntry(textResponse("b")))
	adapter.contextWindows = map[string]int{"small": 64000, "large": 256000}
	h := newHarness(t, adapter, nil)
	a := h.create(t, "capacity-switch", &coreagent.AgentOptions{Provider: "mock", Model: "small"})
	send(t, a, "first")
	waitIdle(t, a)
	if err := a.Model().Select(coreagent.ModelSelection{Provider: "mock", Model: "large"}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "second")
	waitIdle(t, a)

	var windows []int
	for _, event := range eventsOf(a.Session(), session.EventRequestContext) {
		data := decode[session.RequestContext](t, event)
		if data.ContextWindow == nil {
			windows = append(windows, 0)
			continue
		}
		windows = append(windows, *data.ContextWindow)
	}
	if !slices.Equal(windows, []int{64000, 256000}) {
		t.Fatalf("windows = %v", windows)
	}
}

func TestRequestContextDeduplicatesARouteWithoutCapacity(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("a")), chunksEntry(textResponse("b")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "capacity-absent", nil)
	send(t, a, "first")
	waitIdle(t, a)
	send(t, a, "second")
	waitIdle(t, a)
	records := eventsOf(a.Session(), session.EventRequestContext)
	if len(records) != 1 {
		t.Fatalf("request/context = %d", len(records))
	}
	data := decode[session.RequestContext](t, records[0])
	if data.Provider != "mock" || data.Model != "mock" || data.ContextWindow != nil {
		t.Fatalf("record = %+v", data)
	}
}

func TestRequestContextClearsAPreviousCapacity(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("a")), chunksEntry(textResponse("b")))
	adapter.contextWindows = map[string]int{"known": 64000}
	h := newHarness(t, adapter, nil)
	a := h.create(t, "capacity-clear", &coreagent.AgentOptions{Provider: "mock", Model: "known"})
	send(t, a, "first")
	waitIdle(t, a)
	if err := a.Model().Select(coreagent.ModelSelection{Provider: "mock", Model: "unknown"}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "second")
	waitIdle(t, a)
	var windows []string
	for _, event := range eventsOf(a.Session(), session.EventRequestContext) {
		data := decode[session.RequestContext](t, event)
		if data.ContextWindow == nil {
			windows = append(windows, data.Model+":none")
		} else {
			windows = append(windows, data.Model+":"+itoaInt(*data.ContextWindow))
		}
	}
	if !slices.Equal(windows, []string{"known:64000", "unknown:none"}) {
		t.Fatalf("windows = %v", windows)
	}
	// The clears are separate records, so the route change is fully explained
	// by the log.
	if len(windows) != 2 {
		t.Fatalf("records = %d", len(windows))
	}
}

func itoaInt(value int) string {
	return strings.TrimSpace(json.Number(jsonInt(value)).String())
}

func jsonInt(value int) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

// TestRequestReconstructionInjectDuringRequestJoinsTheNextStep ports "an
// inject() during the agent/request waterfall joins the NEXT request".
func TestRequestReconstructionInjectDuringRequestJoinsTheNextStep(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "echo", map[string]any{"text": "one"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	if _, err := h.tools.Register(h.root, echoTool(t, "echo", nil)); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "inject-next", nil)
	injected := false
	if _, err := coreagent.OnRequest(h.root, func(_ context.Context, payload coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		if !injected && payload.Turn == 1 && payload.Step == 1 {
			injected = true
			if err := payload.Agent.Inject(userMessage("late context")); err != nil {
				return llm.LlmCallConfig{}, err
			}
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	first := encodedMessages(t, requests[0].Messages)
	second := encodedMessages(t, requests[1].Messages)
	if strings.Contains(strings.Join(first, "\n"), `"late context"`) || !strings.Contains(strings.Join(second, "\n"), `"late context"`) {
		t.Fatalf("the injected context must join the next request only:\nfirst=%v\nsecond=%v", first, second)
	}
}
