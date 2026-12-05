// Port of the `pressure measurement and retention`, `model-switch pressure`
// and `automatic listener` cases of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts.
//
// Only the model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `core/agent-loop/tests/mock-adapter.ts`, extended here with per-provider
// context windows exactly as the spec's ContextAdapter /
// RoutedContextAdapter do); the plugin, the loop, the agent, the session log
// and the projections are real.

package compactionbasic

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	compactiontoolresultpruner "github.com/zeokeel/zeokeel/packages/compaction/compaction-tool-result-pruner"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// routedAdapter is the scripted adapter plus the spec's ContextAdapter /
// RoutedContextAdapter: each provider declares its own context window, and an
// optional image pricing table makes it a priced route.
type routedAdapter struct {
	*agentlooptestkit.MockAdapter
	windows map[string]int
	pricing llm.LlmImageRequestPricing
	// beforeResolve runs inside ResolveModel; DSH's specs spy on
	// `ctx.llm.resolveModelInfo` to change or fail the destination capacity
	// lookup from that window.
	beforeResolve func(provider, model string) error
}

// ImageRequestPricing implements llm.ImagePricingAdapter: nil declares none.
func (a *routedAdapter) ImageRequestPricing(string, string) llm.LlmImageRequestPricing {
	return a.pricing
}

// ResolveModel echoes the adapter's model metadata with the provider window.
func (a *routedAdapter) ResolveModel(c context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	if a.beforeResolve != nil {
		if err := a.beforeResolve(provider, model); err != nil {
			return llm.LlmResolvedModelInfo{}, err
		}
	}
	info, err := a.MockAdapter.ResolveModel(c, provider, model)
	if err != nil {
		return info, err
	}
	if window, ok := a.windows[provider]; ok {
		info.Context = &llm.LlmModelContext{ContextWindow: window}
	}
	return info, nil
}

// PrepareCall keeps the adapter's prepare hook and applies this wrapper's
// route metadata (the embedded PrepareCall would resolve without a window).
func (a *routedAdapter) PrepareCall(c context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	info, err := a.ResolveModel(c, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// basicBench is the real service stack around compaction-basic.
type basicBench struct {
	root    cordis.Context
	adapter *routedAdapter
	harness *agentlooptestkit.Harness
	engine  *BasicCompactionEngine
	meter   *tokenmeter.TokenMeter
	store   *session.SessionStore
	tools   *tools.ToolsService
	plugin  *cordis.Fiber
}

// benchConfig is one bench's wiring: the plugin config, the declared
// per-provider windows, and the scripted model calls.
type benchConfig struct {
	plugin map[string]any
	// windows are the provider context windows (absent = no capacity).
	windows map[string]int
	// providers are the routes the one scripted adapter serves (default
	// ["mock"]).
	providers []string
	entries   []agentlooptestkit.ScriptEntry
	// pricing is the optional request-image pricing every route declares.
	pricing llm.LlmImageRequestPricing
	// before mounts extra plugins before compaction-basic (e.g. the pruner).
	before []benchPlugin
}

// bootBench mounts the real dependencies, compaction-basic, the real loop and
// the scripted adapter, in that order.
func bootBench(t *testing.T, config benchConfig) *basicBench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	mountBenchPlugin(t, root, tokenmeter.Plugin{}, nil)
	for _, entry := range config.before {
		mountBenchPlugin(t, root, entry.plugin, entry.config)
	}
	pluginFiber, err := root.Plugin(&Plugin{}, config.plugin)
	if err != nil {
		t.Fatalf("%s: %v", Name, err)
	}
	if pluginFiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", Name, pluginFiber.State(), pluginFiber.Error())
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &routedAdapter{MockAdapter: agentlooptestkit.NewMockAdapter(config.entries...),
		windows: config.windows, pricing: config.pricing}
	providers := config.providers
	if len(providers) == 0 {
		providers = []string{"mock"}
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, providers, adapter); err != nil {
		t.Fatal(err)
	}
	compactionService, _ := cordis.Get(root, compaction.Key)
	engine, ok := compactionService.(*BasicCompactionEngine)
	if !ok {
		t.Fatalf("ctx.compaction is %T", compactionService)
	}
	meter, _ := cordis.Get(root, tokenmeter.Key)
	store, _ := cordis.Get(root, session.Key)
	toolsService, _ := cordis.Get(root, tools.Key)
	return &basicBench{root: root, adapter: adapter, harness: harness, engine: engine, meter: meter,
		store: store, tools: toolsService, plugin: pluginFiber}
}

// benchPlugin is one extra plugin mount.
type benchPlugin struct {
	plugin cordis.Plugin
	config cordis.Value
}

// mountBenchPlugin activates one plugin and fails the test when it does not
// reach Active.
func mountBenchPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
}

// create makes one real agent on the mock route.
func (b *basicBench) create(t *testing.T, id string) coreagent.Agent {
	t.Helper()
	agent, err := b.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

// turn sends one follow-up prompt and waits for the agent to settle.
func (b *basicBench) turn(t *testing.T, agent coreagent.Agent, text string) {
	t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitBenchIdle(t, agent)
}

// waitBenchIdle waits for quiescence.
func waitBenchIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(c); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// eventTypes lists the session's event types in order.
func eventTypes(events []session.SessionEvent) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, event.Type)
	}
	return out
}

// countType counts one event type.
func countType(types []string, eventType string) int {
	total := 0
	for _, candidate := range types {
		if candidate == eventType {
			total++
		}
	}
	return total
}

// Warning messages at or above LogWarn.
func (b *basicBench) warnings() []string {
	out := []string{}
	for _, record := range b.root.LoggerService().Records() {
		if record.Level == cordis.LogWarn || record.Level == cordis.LogError {
			out = append(out, record.Message)
		}
	}
	return out
}

// compactionEvents are the durable `compaction/*` events.
func compactionEvents(s *session.Session) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range s.Events() {
		if strings.HasPrefix(event.Type, "compaction/") {
			out = append(out, event)
		}
	}
	return out
}

// deadline-friendly helper to await a condition.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestCompactsBeforeAStepAboveThresholdAndRemainsIdleBelowIt is DSH's
// `compacts before a step above threshold using the durable routed model and
// remains idle below it`.
func TestCompactsBeforeAStepAboveThresholdAndRemainsIdleBelowIt(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
		windows: map[string]int{"mock": 4000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("third answer")),
		},
	})
	agent := bench.create(t, "pressure")
	// Two priced turns stay below the 2,000-token threshold of the 4,000-token
	// window; the third step opens above it.
	bench.turn(t, agent, strings.Repeat("fixture ", 600))
	bench.turn(t, agent, strings.Repeat("fixture ", 600))
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("compacted below threshold: %v", eventTypes(agent.Session().Events()))
	}
	if got := len(bench.adapter.Requests()); got != 2 {
		t.Fatalf("below-threshold requests = %d", got)
	}

	bench.turn(t, agent, strings.Repeat("recent tail ", 10))

	requests := bench.adapter.Requests()
	if len(requests) != 4 {
		t.Fatalf("requests = %d (%v)", len(requests), eventTypes(agent.Session().Events()))
	}
	if requests[2].Purpose != LlmRequestPurposeCompaction {
		t.Fatalf("second request purpose = %q", requests[2].Purpose)
	}
	if requests[2].Provider != "mock" || requests[2].Model != "mock" {
		t.Fatalf("summary route = %s/%s", requests[2].Provider, requests[2].Model)
	}
	carried := false
	for _, message := range requests[3].Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && strings.Contains(block.Text, summaryOpenTag) {
				carried = true
			}
		}
	}
	if !carried {
		t.Fatalf("the compacted step did not carry the checkpoint")
	}
	events := agent.Session().Events()
	types := eventTypes(events)
	if countType(types, compaction.EventStart) != 1 || countType(types, compaction.EventSummary) != 1 ||
		countType(types, compaction.EventEnd) != 1 {
		t.Fatalf("compaction events: %v", types)
	}
	// The automatic bracket is owned by the open turn.
	var start *session.SessionEvent
	for index := range events {
		if events[index].Type == compaction.EventStart {
			start = &events[index]
		}
	}
	data, err := session.DecodeData[compaction.StartData](*start)
	if err != nil {
		t.Fatal(err)
	}
	if data.Turn == nil || *data.Turn != 3 {
		t.Fatalf("compaction owner turn = %v", data.Turn)
	}
	turnEnds := []session.SessionEvent{}
	for _, event := range events {
		if event.Type == session.EventTurnEnd {
			turnEnds = append(turnEnds, event)
		}
	}
	end, err := session.DecodeData[session.TurnEndData](turnEnds[len(turnEnds)-1])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// selectModel records the next step's route on the real agent.
func selectModel(t *testing.T, agent coreagent.Agent, provider, model string) {
	t.Helper()
	if err := agent.Model().Select(coreagent.ModelSelection{Provider: provider, Model: model}); err != nil {
		t.Fatal(err)
	}
}

// lastTurnEnd reads the newest `turn/end` reason.
func lastTurnEnd(t *testing.T, s *session.Session) session.TurnEndReason {
	t.Helper()
	events := s.Events()
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventTurnEnd {
			continue
		}
		data, err := session.DecodeData[session.TurnEndData](events[index])
		if err != nil {
			t.Fatal(err)
		}
		return data.Reason
	}
	t.Fatalf("no turn/end in %v", eventTypes(events))
	return session.TurnEndReason{}
}

// TestModelSwitchCompactsOnThePreviousRouteBeforeTheStepOpens is DSH's
// `checks the newly selected window and summarizes with the previous model
// before the step opens`.
func TestModelSwitchCompactsOnThePreviousRouteBeforeTheStepOpens(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("small answer")),
		},
	})
	agent := bench.create(t, "switch")
	for range 4 {
		bench.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	if got := len(bench.adapter.Requests()); got != 4 {
		t.Fatalf("seeded requests = %d", got)
	}

	selectModel(t, agent, "small", "small")
	bench.turn(t, agent, "after the switch")

	requests := bench.adapter.Requests()
	if len(requests) != 6 {
		t.Fatalf("requests = %d (%v)", len(requests), eventTypes(agent.Session().Events()))
	}
	summary := requests[4]
	if summary.Purpose != LlmRequestPurposeCompaction {
		t.Fatalf("summary purpose = %q", summary.Purpose)
	}
	// The previous route summarizes: the selected route never wrote the summary.
	if summary.Provider != "mock" || summary.Model != "mock" {
		t.Fatalf("summary route = %s/%s", summary.Provider, summary.Model)
	}
	if requests[5].Provider != "small" || requests[5].Model != "small" {
		t.Fatalf("stepped route = %s/%s", requests[5].Provider, requests[5].Model)
	}
	carried := false
	for _, message := range requests[5].Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && strings.Contains(block.Text, summaryOpenTag) {
				carried = true
			}
		}
	}
	if !carried {
		t.Fatal("the switched step did not carry the checkpoint")
	}
	events := agent.Session().Events()
	types := eventTypes(events)
	if countType(types, compaction.EventSummary) != 1 {
		t.Fatalf("compaction events: %v", types)
	}
	// The compaction closes before the switched step's own request envelope.
	summarySeq, headerSeq := session.SessionSeq(-1), session.SessionSeq(-1)
	for _, event := range events {
		if event.Type == compaction.EventSummary {
			summarySeq = event.Seq
		}
		if event.Type == session.EventRequestHeader && event.Seq > summarySeq {
			headerSeq = event.Seq
		}
	}
	if headerSeq < 0 || summarySeq < 0 {
		t.Fatalf("summary seq %d, switched header seq %d (%v)", summarySeq, headerSeq, types)
	}
	header, err := session.DecodeData[session.RequestHeaderData](events[headerSeq])
	if err != nil {
		t.Fatal(err)
	}
	if header.Header.Config.Provider != "small" || header.Header.Config.Model != "small" {
		t.Fatalf("switched header = %+v", header.Header.Config)
	}
	if reason := lastTurnEnd(t, agent.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end = %+v", reason)
	}
}

// TestModelSwitchCompactionFailureKeepsThePreviousRoute is DSH's `rejects a
// failed summary without committing the destination model` plus
// `reports a non-Error capacity failure without changing the route`.
func TestModelSwitchCompactionFailureKeepsThePreviousRoute(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("unused")),
		},
	})
	agent := bench.create(t, "switch-failure")
	for range 4 {
		bench.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	before := agent.Session().RequestHeader()
	if before == nil || before.Config.Provider != "mock" {
		t.Fatalf("previous header = %+v", before)
	}

	selectModel(t, agent, "small", "small")
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("switch")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitBenchIdle(t, agent)

	reason := lastTurnEnd(t, agent.Session())
	if reason.Kind != session.TurnEndError || reason.Error == nil {
		t.Fatalf("turn end = %+v", reason)
	}
	if reason.Error.Code != "MODEL_SWITCH_COMPACTION_FAILED" {
		t.Fatalf("failure code = %q (%s)", reason.Error.Code, reason.Error.Message)
	}
	if !strings.Contains(reason.Error.Message, "context compaction failed") ||
		!strings.Contains(reason.Error.Message, "no context capacity for small/small") {
		t.Fatalf("failure message = %q", reason.Error.Message)
	}
	if got := agent.Session().RequestHeader(); got != nil && got.Config.Provider != "mock" {
		t.Fatalf("the destination route was committed: %+v", got)
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("compaction events after a refused switch: %v", eventTypes(agent.Session().Events()))
	}
	// The refused switch spent no model call: the claimed prompt returned to
	// the queue and the previous route stays usable.
	if got := len(bench.adapter.Requests()); got != 4 {
		t.Fatalf("requests = %d", got)
	}
}

// TestModelSwitchSkipsUnchangedAndDisabledSteps is DSH's `skips initial,
// unchanged, below-threshold, disabled and already cancelled steps`.
func TestModelSwitchSkipsUnchangedAndDisabledSteps(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 0},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
		},
	})
	agent := bench.create(t, "switch-unchanged")
	for range 4 {
		bench.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	requests := len(bench.adapter.Requests())
	// An unchanged selection keeps the latest durable route: no switch check.
	selectModel(t, agent, "mock", "mock")
	bench.turn(t, agent, "unchanged")
	if got := len(bench.adapter.Requests()); got != requests+1 {
		t.Fatalf("unchanged selection spent %d requests", got-requests)
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("unchanged selection compacted: %v", eventTypes(agent.Session().Events()))
	}

	// auto:false installs neither automatic listener.
	disabled := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "auto": false, "thresholdRatio": 0.5, "retainTokens": 0},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("small answer")),
		},
	})
	agent = disabled.create(t, "switch-disabled")
	for range 4 {
		disabled.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	selectModel(t, agent, "small", "small")
	disabled.turn(t, agent, "after the switch")
	for _, request := range disabled.adapter.Requests() {
		if request.Purpose == LlmRequestPurposeCompaction {
			t.Fatal("auto:false summarized")
		}
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("auto:false compacted: %v", eventTypes(agent.Session().Events()))
	}
}

// overflowFailure is DSH's `overflow()`: the canonical context-overflow
// provider failure.
func overflowFailure(message string) llm.LlmFailure {
	return llm.LlmFailure{Message: message, Code: llm.ContextWindowExceededCode}
}

// dispatchOverflow runs the real `agent/request-error` waterfall for one
// canonical overflow, reporting whether a listener authorized a retry.
func dispatchOverflow(t *testing.T, bench *basicBench, agent coreagent.Agent, failure llm.LlmFailure,
	signal context.Context, next func(c context.Context) (*coreagent.RequestErrorAction, error)) bool {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	if next == nil {
		next = func(context.Context) (*coreagent.RequestErrorAction, error) { return nil, nil }
	}
	action, err := coreagent.Waterfall(coreagent.AgentEvents(bench.root, agent, nil), signal,
		coreagent.EventRequestError, coreagent.RequestErrorPayload{
			Turn: 1, Step: 1, Provider: "mock", Failure: failure,
		}, next)
	if err != nil {
		t.Fatalf("agent/request-error: %v", err)
	}
	return action != nil && action.Kind == coreagent.RequestErrorRetry
}

// appendSessionEvent appends one fixture event to a live agent's session.
func appendSessionEvent(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

// seedRoutedConversation appends DSH's `conversation(turns)` fixture to a live
// session and leaves one open turn.
func seedRoutedConversation(t *testing.T, agent coreagent.Agent, turns int, text, system string) {
	t.Helper()
	s := agent.Session()
	for turn := 1; turn <= turns; turn++ {
		appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
		if turn == 1 && system != "" {
			appendSessionEvent(t, s, session.EventSystemMessage, session.SystemMessageData{
				Turn: turn, Step: 1, Message: llm.CreateSystemMessage(system),
			}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		}
		appendSessionEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text + " user")}, llm.MessageSource{Kind: llm.SourceUser}),
			&session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil)
		if turn == 1 {
			appendSessionEvent(t, s, session.EventRequestHeader, session.RequestHeaderData{
				Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}},
				Reason: session.HeaderInitial,
			}, nil)
		}
		appendSessionEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text + " assistant")},
				llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
		appendSessionEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	}
	appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turns + 1}, nil)
}

// seedOversizedToolResult appends DSH's `oversizedToolResult()` fixture: one
// closed routed tool step (an over-budget tool result), then an open turn.
func seedOversizedToolResult(t *testing.T, agent coreagent.Agent, chars int, compactablePrompt bool) session.SessionSeq {
	t.Helper()
	s := agent.Session()
	callID := llm.ToolCallID("oversized")
	appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	if compactablePrompt {
		appendSessionEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(strings.Repeat("older history ", 200))}, llm.MessageSource{Kind: llm.SourceUser}),
			&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	}
	appendSessionEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	appendSessionEvent(t, s, session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}},
		Reason: session.HeaderInitial,
	}, nil)
	appendSessionEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.ToolCallBlock(callID, "bash", "{}")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendSessionEvent(t, s, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: callID, Name: "bash", Arguments: "{}"}, nil)
	result := appendSessionEvent(t, s, session.EventToolResult, session.ToolResultData{
		Turn: 1, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("X", chars))},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendSessionEvent(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	appendSessionEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	return result.Seq
}

// TestOverflowRecoveryRetriesOnlyAfterTheSurfaceAdvances is DSH's
// `force-compacts below normal pressure for canonical overflow and retries only
// after replacement`, driven through real turns.
func TestOverflowRecoveryRetriesOnlyAfterTheSurfaceAdvances(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse(llm.ContextWindowExceededCode, "provider overflow")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered")),
		},
	})
	agent := bench.create(t, "overflow-recovery")
	bench.turn(t, agent, strings.Repeat("history ", 400))
	firstUser := session.SessionSeq(-1)
	for _, event := range agent.Session().Events() {
		if event.Type == session.EventUserMessage && firstUser < 0 {
			firstUser = event.Seq
		}
	}
	bench.turn(t, agent, "one more question")

	requests := bench.adapter.Requests()
	if len(requests) != 4 {
		t.Fatalf("requests = %d (%v)", len(requests), eventTypes(agent.Session().Events()))
	}
	if requests[1].Purpose != "" || requests[2].Purpose != LlmRequestPurposeCompaction {
		t.Fatalf("purposes = %q, %q", requests[1].Purpose, requests[2].Purpose)
	}
	carried := false
	for _, message := range requests[3].Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && strings.Contains(block.Text, summaryOpenTag) {
				carried = true
			}
		}
	}
	if !carried {
		t.Fatal("the retried request did not carry the checkpoint")
	}
	types := eventTypes(agent.Session().Events())
	if countType(types, compaction.EventSummary) != 1 {
		t.Fatalf("compaction events: %v", types)
	}
	// The forced reduction advanced the surface and shadowed the older span.
	if generation := agent.Session().Surface().ReplaceGeneration(); generation < 1 {
		t.Fatalf("replace generation = %d", generation)
	}
	shadowed, checkpoint := true, false
	for _, node := range agent.Session().Surface().Nodes() {
		if node == firstUser {
			shadowed = false
		}
		if event, ok := agent.Session().EventAt(node); ok && event.Type == session.EventUserMessage {
			if message, err := agent.Session().DeriveEventMessage(event); err == nil && message != nil {
				for _, block := range message.Content {
					if block.Type == llm.BlockText && strings.Contains(block.Text, summaryOpenTag) {
						checkpoint = true
					}
				}
			}
		}
	}
	if !shadowed || !checkpoint {
		t.Fatalf("surface shadowed=%v checkpoint=%v", shadowed, checkpoint)
	}
	// The prompt that failed kept its place after the forced reduction.
	retriedText := ""
	for _, message := range requests[3].Messages {
		for _, block := range message.Content {
			retriedText += block.Text
		}
	}
	if !strings.Contains(retriedText, "one more question") {
		t.Fatalf("the retried request lost its prompt: %q", retriedText)
	}
	if strings.Contains(retriedText, strings.Repeat("history ", 400)) {
		t.Fatal("the shadowed history still reaches the model")
	}
	if reason := lastTurnEnd(t, agent.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end = %+v", reason)
	}
}

// TestOverflowPruningAloneAuthorizesRetry is DSH's `authorizes overflow retry
// when pruning alone advances an indivisible surface`.
func TestOverflowPruningAloneAuthorizesRetry(t *testing.T) {
	bench := bootBench(t, benchConfig{
		before:  []benchPlugin{{plugin: &compactiontoolresultpruner.Plugin{}, config: map[string]any{"thresholdChars": 100, "headChars": 20, "tailChars": 10}}},
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{},
	})
	agent := bench.create(t, "overflow-prune-only")
	seedOversizedToolResult(t, agent, 3000, false)

	if !dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("no retry authorized after a durable prune")
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 1 {
		t.Fatalf("replace generation = %d", generation)
	}
	types := eventTypes(agent.Session().Events())
	if countType(types, compaction.EventSummary) != 0 {
		t.Fatalf("summarized without squeezing: %v", types)
	}
	if len(bench.adapter.Requests()) != 0 {
		t.Fatalf("requests = %d", len(bench.adapter.Requests()))
	}
}

// TestOverflowRetriesFromADurablePruneWhenSummarizationThrows is DSH's
// `retries from a durable prune when later overflow summarization throws`.
func TestOverflowRetriesFromADurablePruneWhenSummarizationThrows(t *testing.T) {
	bench := bootBench(t, benchConfig{
		before:  []benchPlugin{{plugin: &compactiontoolresultpruner.Plugin{}, config: map[string]any{"thresholdChars": 100, "headChars": 20, "tailChars": 10}}},
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ThrowEntry(errors.New("summary unavailable after prune")),
		},
	})
	bench.root.LoggerService().ClearBuffer()
	agent := bench.create(t, "overflow-durable-prune")
	seedOversizedToolResult(t, agent, 3000, true)

	if !dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("no retry authorized after durable surface progress")
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 1 {
		t.Fatalf("replace generation = %d", generation)
	}
	types := eventTypes(agent.Session().Events())
	if countType(types, compaction.EventSummary) != 0 {
		t.Fatalf("summarized despite the failure: %v", types)
	}
	if !slicesContainsWarn(bench.warnings(), "retrying from the replacement surface") {
		t.Fatalf("warnings = %v", bench.warnings())
	}
}

// slicesContainsWarn reports whether any message contains text.
func slicesContainsWarn(messages []string, text string) bool {
	for _, message := range messages {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// TestOverflowRetryHonorsTheRouteCap is DSH's `honors retry caps and ignores
// non-context failures` plus `applies the routed model override to the
// overflow retry cap`.
func TestOverflowRetryHonorsTheRouteCap(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin: map[string]any{
			"headroomTokens": 0, "maxTokens": 8192, "maxOverflowRetries": 2,
			"modelPolicies": []any{map[string]any{"provider": "mock", "model": "mock", "maxOverflowRetries": 1}},
		},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second checkpoint")),
		},
	})
	agent := bench.create(t, "overflow-caps")
	seedRoutedConversation(t, agent, 3, strings.Repeat("filler ", 120), "")

	// Another failure class never spends the overflow budget.
	if dispatchOverflow(t, bench, agent, llm.LlmFailure{Message: "rate limit", Code: "RATE_LIMIT"}, nil, nil) {
		t.Fatal("a non-overflow failure authorized a retry")
	}
	if got := len(bench.adapter.Requests()); got != 0 {
		t.Fatalf("non-overflow failure spent %d requests", got)
	}
	// The routed policy lowers the service-wide cap from two to one.
	if !dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("first overflow did not retry")
	}
	if got := len(bench.adapter.Requests()); got != 1 {
		t.Fatalf("first overflow spent %d requests", got)
	}
	if dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("the routed retry cap was not honored")
	}
	if got := len(bench.adapter.Requests()); got != 1 {
		t.Fatalf("exhausted budget spent %d requests", got)
	}
}

// TestOverflowDelegatesWithoutADurableRoute is DSH's `delegates canonical
// overflow when no durable routed target exists`.
func TestOverflowDelegatesWithoutADurableRoute(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 10000},
	})
	agent := bench.create(t, "overflow-headerless")
	appendSessionEvent(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)

	delegated := 0
	next := func(context.Context) (*coreagent.RequestErrorAction, error) {
		delegated++
		return nil, nil
	}
	if dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, next) {
		t.Fatal("recovered without a durable routed target")
	}
	if delegated != 1 {
		t.Fatalf("delegations = %d", delegated)
	}
}

// TestOverflowCancellationPreventsRetry is DSH's `does not retry when
// cancellation lands during an awaited compaction`.
func TestOverflowCancellationPreventsRetry(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("unused")),
		},
	})
	agent := bench.create(t, "overflow-cancel-during")
	seedRoutedConversation(t, agent, 3, strings.Repeat("filler ", 120), "")
	controller, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	if _, err := session.OnEvent(bench.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == agent.Session() && event.Type == compaction.EventSummary {
			cancel(errors.New("cancelled during summary"))
		}
	}); err != nil {
		t.Fatal(err)
	}

	if dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), controller, nil) {
		t.Fatal("retried after cancellation")
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 1 {
		t.Fatalf("replace generation = %d", generation)
	}
	if got := len(bench.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
}

// TestOverflowBudgetResetsWithEachAnsweredRequest is the reset half of DSH's
// `honors retry caps`: a successful response starts a fresh recovery sequence,
// so the same agent can recover again on a later turn.
func TestOverflowBudgetResetsWithEachAnsweredRequest(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "maxOverflowRetries": 1, "thresholdRatio": 1, "retainTokens": 0},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse(llm.ContextWindowExceededCode, "provider overflow")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse(llm.ContextWindowExceededCode, "provider overflow")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered again")),
		},
	})
	agent := bench.create(t, "overflow-reset")
	bench.turn(t, agent, strings.Repeat("history ", 200))
	bench.turn(t, agent, "second request")
	if got := len(bench.adapter.Requests()); got != 4 {
		t.Fatalf("second turn requests = %d (%v)", got, eventTypes(agent.Session().Events()))
	}
	// The answered retry reset the cap, so a later overflow recovers again.
	bench.turn(t, agent, "third request")
	requests := bench.adapter.Requests()
	if len(requests) != 7 {
		t.Fatalf("requests = %d (%v)", len(requests), eventTypes(agent.Session().Events()))
	}
	if requests[4].Purpose != "" || requests[5].Purpose != LlmRequestPurposeCompaction {
		t.Fatalf("second recovery purposes = %q, %q", requests[4].Purpose, requests[5].Purpose)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != 2 {
		t.Fatalf("compaction summaries = %d", got)
	}
	if reason := lastTurnEnd(t, agent.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("turn end = %+v", reason)
	}
}

// TestModelSwitchStopsAfterTheDestinationRetryBudget is DSH's `stops after the
// destination retry budget while retaining completed checkpoints`.
func TestModelSwitchStopsAfterTheDestinationRetryBudget(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100, "compactionRetries": 2},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 1600))),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 1500))),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 1400))),
		},
	})
	agent := bench.create(t, "switch-budget")
	for range 4 {
		bench.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	selectModel(t, agent, "small", "small")
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("switch")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitBenchIdle(t, agent)

	reason := lastTurnEnd(t, agent.Session())
	if reason.Kind != session.TurnEndError || reason.Error == nil ||
		reason.Error.Code != "MODEL_SWITCH_COMPACTION_FAILED" ||
		!strings.Contains(reason.Error.Message, "still above threshold after 3 compaction attempts") {
		t.Fatalf("turn end = %+v", reason)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != 3 {
		t.Fatalf("completed checkpoints = %d", got)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventEnd); got != 3 {
		t.Fatalf("closed attempts = %d", got)
	}
}

// TestModelSwitchRejectsAnIndivisibleTail is DSH's `rejects an oversized
// indivisible tail instead of accepting the switch` and `rejects pressure with
// no compactable span before making a summary call`.
func TestModelSwitchRejectsAnIndivisibleTail(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("only")),
		},
	})
	agent := bench.create(t, "switch-indivisible")
	bench.turn(t, agent, strings.Repeat("large ", 800))
	selectModel(t, agent, "small", "small")
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("switch")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitBenchIdle(t, agent)

	reason := lastTurnEnd(t, agent.Session())
	if reason.Kind != session.TurnEndError || reason.Error == nil ||
		reason.Error.Code != "MODEL_SWITCH_COMPACTION_FAILED" ||
		!strings.Contains(reason.Error.Message, "no safe compaction range") {
		t.Fatalf("turn end = %+v", reason)
	}
	for _, request := range bench.adapter.Requests() {
		if request.Purpose == LlmRequestPurposeCompaction {
			t.Fatal("summarized without a compactable span")
		}
	}
}

// TestModelSwitchRetainsAnExplicitSummaryTarget is DSH's `retains an explicit
// summary target when switching models`.
func TestModelSwitchRetainsAnExplicitSummaryTarget(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin: map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100,
			"summarizationProvider": "mock", "summarizationModel": "summary"},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("three")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("four")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("small answer")),
		},
	})
	agent := bench.create(t, "switch-summary-target")
	for range 4 {
		bench.turn(t, agent, strings.Repeat("fixture ", 80))
	}
	selectModel(t, agent, "small", "small")
	bench.turn(t, agent, "switch")
	for _, request := range bench.adapter.Requests() {
		if request.Purpose != LlmRequestPurposeCompaction {
			continue
		}
		if request.Model != "summary" {
			t.Fatalf("summary model = %q", request.Model)
		}
	}
}

// TestModelSwitchDropsAnAdapterDefaultedReservation is DSH's `drops an
// adapter-defaulted output reservation so the destination materializes its own`.
func TestModelSwitchDropsAnAdapterDefaultedReservation(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin: map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100,
			"modelPolicies": []any{map[string]any{"provider": "small", "model": "small", "retainTokens": 0}}},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("one")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("two")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("small answer")),
		},
	})
	agent := bench.create(t, "switch-adapter-default")
	bench.turn(t, agent, strings.Repeat("fixture ", 80))
	maxTokens := 700
	appendSessionEvent(t, agent.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{
			Config:          llm.LlmCallConfig{Provider: "mock", Model: "mock", MaxTokens: &maxTokens},
			AdapterDefaults: &llm.LlmCallConfigAdapterDefaults{MaxTokens: true},
		},
		Reason: session.HeaderChange,
	}, nil)
	selectModel(t, agent, "small", "small")
	bench.turn(t, agent, "switch")
	for _, request := range bench.adapter.Requests() {
		if request.Purpose == LlmRequestPurposeCompaction {
			t.Fatal("compacted after dropping the adapter-defaulted reservation")
		}
	}
}

// TestModelSwitchListenerIsRemovedWithThePluginFiber is DSH's `removes the
// switch check when the contributing plugin is unloaded`.
func TestModelSwitchListenerIsRemovedWithThePluginFiber(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 0},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries:   []agentlooptestkit.ScriptEntry{},
	})
	agent := bench.create(t, "switch-unloaded")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 80), "")
	if err := bench.plugin.Dispose(); err != nil {
		t.Fatal(err)
	}
	decision := dispatchPreStepFor(t, bench, agent, coreagent.ModelSelection{Provider: "small", Model: "small"})
	if decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("decision = %+v", decision)
	}
	if got := len(bench.adapter.Requests()); got != 0 {
		t.Fatalf("requests = %d", got)
	}
}

// dispatchPreStepFor runs the real `agent/pre-step` waterfall for one proposed
// selection.
func dispatchPreStepFor(t *testing.T, bench *basicBench, agent coreagent.Agent, selection coreagent.ModelSelection) coreagent.PreStepDecision {
	t.Helper()
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(bench.root, agent, nil), context.Background(),
		coreagent.EventPreStep, coreagent.PreStepPayload{Turn: 5, Step: 1, ModelSelection: selection},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}, nil
		})
	if err != nil {
		t.Fatalf("agent/pre-step: %v", err)
	}
	return decision
}

// TestOverflowPreservesTheOriginalErrorWithoutProgress is DSH's `preserves the
// original provider error when recovery throws` and `delegates canonical
// overflow when no replacement is available`.
func TestOverflowPreservesTheOriginalErrorWithoutProgress(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ThrowEntry(errors.New("summary unavailable")),
		},
	})
	bench.root.LoggerService().ClearBuffer()
	agent := bench.create(t, "overflow-no-progress")
	seedRoutedConversation(t, agent, 3, strings.Repeat("filler ", 120), "")
	generation := agent.Session().Surface().ReplaceGeneration()

	delegated := 0
	action := dispatchOverflowAction(t, bench, agent, overflowFailure("original provider overflow"), nil,
		func(context.Context) (*coreagent.RequestErrorAction, error) {
			delegated++
			return nil, nil
		})
	if action != nil {
		t.Fatalf("action = %+v", action)
	}
	if delegated != 1 {
		t.Fatalf("delegations = %d", delegated)
	}
	if got := agent.Session().Surface().ReplaceGeneration(); got != generation {
		t.Fatalf("replace generation = %d", got)
	}
	if !slicesContainsWarn(bench.warnings(), "preserving the original request error") {
		t.Fatalf("warnings = %v", bench.warnings())
	}
}

// TestOverflowZeroBudgetDisablesRecoveryNotPressure is DSH's
// `maxOverflowRetries:0 disables recovery without disabling post-step
// pressure`.
func TestOverflowZeroBudgetDisablesRecoveryNotPressure(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "maxOverflowRetries": 0, "thresholdRatio": 0.5, "retainTokens": 180},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "overflow-zero")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	if decision := dispatchPreStep(t, bench, agent, context.Background()); decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("decision = %+v", decision)
	}
	summaries := countType(eventTypes(agent.Session().Events()), compaction.EventSummary)
	if summaries != 1 {
		t.Fatalf("post-step pressure summaries = %d", summaries)
	}
	if dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("recovered with a zero overflow budget")
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != summaries {
		t.Fatalf("summaries after the refused recovery = %d", got)
	}
}

// dispatchOverflowAction runs the real `agent/request-error` waterfall and
// returns the action.
func dispatchOverflowAction(t *testing.T, bench *basicBench, agent coreagent.Agent, failure llm.LlmFailure,
	signal context.Context, next func(c context.Context) (*coreagent.RequestErrorAction, error)) *coreagent.RequestErrorAction {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	action, err := coreagent.Waterfall(coreagent.AgentEvents(bench.root, agent, nil), signal,
		coreagent.EventRequestError, coreagent.RequestErrorPayload{
			Turn: 1, Step: 1, Provider: "mock", Failure: failure,
		}, next)
	if err != nil {
		t.Fatalf("agent/request-error: %v", err)
	}
	return action
}
