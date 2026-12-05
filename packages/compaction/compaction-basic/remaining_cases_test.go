// Port of the remaining named cases of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts: the
// pressure/meter and model-switch cases that need an engine double, a signal
// injection window, or a numeric fixture sitting between the fixed heuristic
// and the routed price.
//
// The substitutions DSH reaches with `vi.spyOn` are the engine's test hooks
// (`compactIfNeeded`, `compactRegion`, `measure`) and the routed adapter's
// `beforeResolve` window; everything else — the plugin, the real loop, the
// session log, the projections, the token meter and the compaction
// transaction — is real.

package compactionbasic

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// measureSession prices the session under its latest durable request envelope.
func measureSession(t *testing.T, bench *basicBench, s *session.Session) tokenmeter.TokenMeasurement {
	t.Helper()
	measurement, err := bench.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return measurement
}

// measureOnRoute prices the session under one proposed route.
func measureOnRoute(t *testing.T, bench *basicBench, s *session.Session, provider, model string) tokenmeter.TokenMeasurement {
	t.Helper()
	header := session.CanonicalHeader(session.EpochHeader{Config: llm.LlmCallConfig{Provider: provider, Model: model}})
	measurement, err := bench.meter.Measure(s, &header)
	if err != nil {
		t.Fatal(err)
	}
	return measurement
}

// lastRequestHeaderSeq is the seq of the newest durable request envelope.
func lastRequestHeaderSeq(s *session.Session) session.SessionSeq {
	last := session.SessionSeq(-1)
	for _, event := range s.Events() {
		if event.Type == session.EventRequestHeader {
			last = event.Seq
		}
	}
	return last
}

// dispatchPreStepOn runs the real `agent/pre-step` waterfall for one proposed
// selection and returns its admission or error.
func dispatchPreStepOn(t *testing.T, bench *basicBench, agent coreagent.Agent, selection coreagent.ModelSelection,
	signal context.Context) (coreagent.PreStepDecision, error) {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	return coreagent.Waterfall(coreagent.AgentEvents(bench.root, agent, nil), signal,
		coreagent.EventPreStep, coreagent.PreStepPayload{Turn: 5, Step: 1, ModelSelection: selection},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}, nil
		})
}

// TestUsesOneUnifiedMeasurementForEachPressureDecision is DSH's `uses one
// unified measurement for each pressure-and-retention decision`: the pressure
// gate takes exactly one measurement before handing the range to the
// transaction, so retention selection and the pressure verdict share one price
// snapshot.
func TestUsesOneUnifiedMeasurementForEachPressureDecision(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180, "auto": false},
		windows: map[string]int{"mock": 1000},
	})
	agent := bench.create(t, "one-measurement")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	premise := measureSession(t, bench, agent.Session())
	if premise.TotalTokens < 500 {
		t.Fatalf("premise: measured pressure %d is already below the 500-token threshold", premise.TotalTokens)
	}

	stop := errors.New("stop after first decision")
	measurements := 0
	bench.engine.hooks.measure = func(s *session.Session, header *session.EpochHeader) (tokenmeter.TokenMeasurement, error) {
		measurements++
		return bench.meter.Measure(s, header)
	}
	// The transaction's own pricing pass is where DSH's spy on `compactRegion`
	// interposes; the decision under test is everything before it.
	bench.engine.hooks.compactRegion = func(session.SessionSeq, session.SessionSeq, compaction.CompactionAgentContext,
		context.Context) (compaction.CompactionResult, error) {
		return compaction.CompactionResult{}, stop
	}

	_, err := bench.engine.CompactIfNeeded(compaction.CompactionAgentContext{Session: agent.Session()},
		compaction.TriggerPressure, context.Background())
	if !errors.Is(err, stop) {
		t.Fatalf("compactIfNeeded = %v", err)
	}
	if measurements != 1 {
		t.Fatalf("the pressure decision measured the surface %d times", measurements)
	}
}

// fakeCompactionEngine is DSH's
// `vi.spyOn(compact, 'compactIfNeeded').mockResolvedValue(fakeResult)`: it
// reports a committed compaction without touching the surface.
type fakeCompactionEngine struct {
	result *compaction.CompactionResult
	err    error
	calls  int
}

// CompactIfNeeded returns the canned result.
func (f *fakeCompactionEngine) CompactIfNeeded(compaction.CompactionAgentContext, compaction.CompactionTrigger,
	context.Context) (*compaction.CompactionResult, error) {
	f.calls++
	return f.result, f.err
}

// TestDoesNotRetryWhenABackendReportsSuccessWithoutReplacingTheSurface is DSH's
// `does not retry when a backend reports success without replacing the
// surface`: the retry is authorized by durable surface progress, never by a
// result value alone.
func TestDoesNotRetryWhenABackendReportsSuccessWithoutReplacingTheSurface(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 900},
		windows: map[string]int{"mock": 10000},
	})
	agent := bench.create(t, "overflow-no-replacement")
	seedRoutedConversation(t, agent, 2, strings.Repeat("fixture ", 40), "")

	shadowed := agent.Session().Surface().Nodes()
	fake := &fakeCompactionEngine{result: &compaction.CompactionResult{
		CompactionID:       compaction.CompactionId("fake-compaction"),
		StartSeq:           1,
		SummarySeq:         2,
		EndSeq:             3,
		Summary:            []llm.ContentBlock{llm.TextBlock("fake")},
		ShadowedRange:      compaction.ShadowedRange{Start: shadowed[0], End: shadowed[len(shadowed)-1]},
		ShadowedSeqs:       shadowed,
		ShadowedTokenCount: 10,
	}}
	bench.engine.hooks.compactIfNeeded = fake.CompactIfNeeded

	if dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("a result without a replacement authorized a retry")
	}
	if fake.calls != 1 {
		t.Fatalf("recovery attempts = %d", fake.calls)
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("replace generation = %d", generation)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != 0 {
		t.Fatalf("compaction summaries = %d", got)
	}
}

// TestCarriesACallerSetOutputReservationIntoTheDestinationWindow is DSH's
// `carries a caller-set output reservation into the destination window with
// its retention policy`: the previous envelope's 700-token cap leaves the
// destination only 300 message tokens, and the destination's own
// `retainTokens: 0` policy retains no verbatim tail.
func TestCarriesACallerSetOutputReservationIntoTheDestinationWindow(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin: map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100,
			"modelPolicies": []any{map[string]any{"provider": "small", "model": "small", "retainTokens": 0}}},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "switch-reservation")
	seedRoutedConversation(t, agent, 2, strings.Repeat("fixture ", 40), "")
	maxTokens := 700
	appendSessionEvent(t, agent.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock", MaxTokens: &maxTokens}},
		Reason: session.HeaderChange,
	}, nil)

	before := measureSession(t, bench, agent.Session())
	if before.TotalTokens >= 500 {
		t.Fatalf("premise: measured pressure %d is already at the destination threshold", before.TotalTokens)
	}
	if before.TotalTokens < 300 {
		t.Fatalf("fixture: measured pressure %d never reaches the reserve-limited 300-token threshold", before.TotalTokens)
	}

	if decision, err := dispatchPreStepOn(t, bench, agent, coreagent.ModelSelection{Provider: "small", Model: "small"}, nil); err != nil ||
		decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("switch = %+v, %v", decision, err)
	}
	if got := wroteSummary(bench); got != 1 {
		t.Fatalf("summarization requests = %d", got)
	}
	after := measureSession(t, bench, agent.Session())
	if after.TotalTokens >= 300 {
		t.Fatalf("the reserved destination window still holds %d tokens", after.TotalTokens)
	}
}

// TestRepeatedlySummarizesUntilDestinationPressureIsBelowThreshold is DSH's
// `repeatedly summarizes on the previous route until destination pressure is
// below threshold`: the first checkpoint is durable yet still too large, so
// the second attempt condenses the remainder.
func TestRepeatedlySummarizesUntilDestinationPressureIsBelowThreshold(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 1600))),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "switch-two-attempts")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 80), "")
	previousHeader := lastRequestHeaderSeq(agent.Session())

	if decision, err := dispatchPreStepOn(t, bench, agent, coreagent.ModelSelection{Provider: "small", Model: "small"}, nil); err != nil ||
		decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("switch = %+v, %v", decision, err)
	}

	requests := bench.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("summarization requests = %d", len(requests))
	}
	for index, request := range requests {
		if request.Purpose != LlmRequestPurposeCompaction || request.Provider != "mock" || request.Model != "mock" {
			t.Fatalf("request %d = %q on %s/%s", index, request.Purpose, request.Provider, request.Model)
		}
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != 2 {
		t.Fatalf("completed checkpoints = %d", got)
	}
	if after := measureOnRoute(t, bench, agent.Session(), "small", "small"); after.TotalTokens >= 500 {
		t.Fatalf("destination pressure after two attempts = %d", after.TotalTokens)
	}
	if now := lastRequestHeaderSeq(agent.Session()); now != previousHeader {
		t.Fatalf("the switch check wrote a request envelope (%d -> %d)", previousHeader, now)
	}
}

// TestKeepsTheFirstCheckpointAndPermitsRetryAfterASecondAttemptFailure is DSH's
// `keeps the first checkpoint and permits retry after a second-attempt
// <failure>` (summary error, non-shrinking summary, cancellation): the durable first
// checkpoint survives the failed second attempt, and a later switch finishes
// the job.
func TestKeepsTheFirstCheckpointAndPermitsRetryAfterASecondAttemptFailure(t *testing.T) {
	cancelled := errors.New("cancel second summary")
	authFailure := errors.New("summary credentials expired")
	cases := []struct {
		name    string
		second  agentlooptestkit.ScriptEntry
		expects func(t *testing.T, err error)
	}{
		{
			name:   "summary error",
			second: agentlooptestkit.ThrowEntry(authFailure),
			expects: func(t *testing.T, err error) {
				t.Helper()
				var llmError *llm.LlmError
				if !errors.As(err, &llmError) || llmError.Code != "MODEL_SWITCH_COMPACTION_FAILED" {
					t.Fatalf("switch error = %v", err)
				}
				if !strings.Contains(llmError.Message, "summary credentials expired") {
					t.Fatalf("switch message = %q", llmError.Message)
				}
			},
		},
		{
			name: "non-shrinking summary",
			// Longer than the first checkpoint it would replace, so the shrink
			// comparison rejects it without relying on an exact tie.
			second: agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 2400))),
			expects: func(t *testing.T, err error) {
				t.Helper()
				var llmError *llm.LlmError
				if !errors.As(err, &llmError) || llmError.Code != "MODEL_SWITCH_COMPACTION_FAILED" {
					t.Fatalf("switch error = %v", err)
				}
				if !strings.Contains(llmError.Message, "summary is not smaller than the shadowed content") {
					t.Fatalf("switch message = %q", llmError.Message)
				}
			},
		},
		{
			name: "cancellation",
			expects: func(t *testing.T, err error) {
				t.Helper()
				if !errors.Is(err, cancelled) {
					t.Fatalf("switch error = %v, want the caller's cancellation reason", err)
				}
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			controller, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			second := testCase.second
			if testCase.name == "cancellation" {
				second = agentlooptestkit.ComputeEntry(func(*llm.GenerateOptions) []llm.StreamChunk {
					cancel(cancelled)
					return agentlooptestkit.TextResponse("m")
				})
			}
			bench := bootBench(t, benchConfig{
				plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
				windows:   map[string]int{"small": 1000},
				providers: []string{"mock", "small"},
				entries: []agentlooptestkit.ScriptEntry{
					agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(strings.Repeat("m", 1600))),
					second,
					agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
				},
			})
			agent := bench.create(t, "switch-second-attempt")
			seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 80), "")
			previousHeader := lastRequestHeaderSeq(agent.Session())

			_, err := dispatchPreStepOn(t, bench, agent, coreagent.ModelSelection{Provider: "small", Model: "small"}, controller)
			if err == nil {
				t.Fatal("the failed second attempt admitted the switch")
			}
			testCase.expects(t, err)
			if now := lastRequestHeaderSeq(agent.Session()); now != previousHeader {
				t.Fatalf("the refused switch committed a request envelope (%d -> %d)", previousHeader, now)
			}
			types := eventTypes(agent.Session().Events())
			if got := countType(types, compaction.EventSummary); got != 1 {
				t.Fatalf("completed checkpoints = %d", got)
			}
			if got := countType(types, compaction.EventStart); got != 2 {
				t.Fatalf("opened attempts = %d", got)
			}
			if got := countType(types, compaction.EventEnd); got != 2 {
				t.Fatalf("closed attempts = %d", got)
			}
			messages, err := agent.Session().DeriveMessages()
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := false
			for _, message := range messages {
				if compaction.IsCompactCheckpointSource(message.Source) {
					checkpoint = true
				}
			}
			if !checkpoint {
				t.Fatal("the first checkpoint did not survive the failed second attempt")
			}

			// A later switch retries from the durable checkpoint and finishes.
			if decision, retryErr := dispatchPreStepOn(t, bench, agent,
				coreagent.ModelSelection{Provider: "small", Model: "small"}, nil); retryErr != nil ||
				decision.Kind != coreagent.DecisionEnter {
				t.Fatalf("retry = %+v, %v", decision, retryErr)
			}
			if after := measureOnRoute(t, bench, agent.Session(), "small", "small"); after.TotalTokens >= 500 {
				t.Fatalf("destination pressure after the retry = %d", after.TotalTokens)
			}
		})
	}
}

// TestPreservesCancellationWhileResolvingTheDestinationCapacity is DSH's
// `preserves cancellation while resolving the destination capacity`: a cancel
// that lands inside the capacity lookup wins over the wrap that would
// otherwise classify the failure as a refused switch.
func TestPreservesCancellationWhileResolvingTheDestinationCapacity(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 32, "thresholdRatio": 0.5, "retainTokens": 100},
		windows:   map[string]int{"small": 1000},
		providers: []string{"mock", "small"},
	})
	agent := bench.create(t, "switch-capacity-cancel")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	controller, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	cancelled := errors.New("cancel destination check")
	bench.adapter.beforeResolve = func(provider, _ string) error {
		if provider != "small" {
			return nil
		}
		cancel(cancelled)
		return cancelled
	}

	_, err := dispatchPreStepOn(t, bench, agent, coreagent.ModelSelection{Provider: "small", Model: "small"}, controller)
	if !errors.Is(err, cancelled) {
		t.Fatalf("switch error = %v, want the caller's cancellation reason", err)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestAcceptsASummaryLargerThanTheSpanHeuristicWhenTheRoutePriceShrinks is
// DSH's `accepts a summary larger than the span heuristic when the route price
// shrinks`: the fixed heuristic prices the shadowed image message below a
// framed summary, while the routed price keeps the replacement a strict
// reduction of route pressure.
func TestAcceptsASummaryLargerThanTheSpanHeuristicWhenTheRoutePriceShrinks(t *testing.T) {
	const visualTokens, imageText = 300, "request preview"
	summaryText := strings.Repeat("s", 100)
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "auto": false},
		windows: map[string]int{"mock": 1000},
		pricing: fixedImagePricing{visualTokens: visualTokens, text: imageText},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(summaryText)),
		},
	})
	s := imageDenseSessionOfTurns(t, 1)
	before, err := bench.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	imageNode := before.Nodes[0]
	framed := bench.meter.EstimateMessage(llm.CreateUserMessage(FrameSummary([]llm.ContentBlock{llm.TextBlock(summaryText)}),
		llm.MessageSource{Kind: llm.SourceUser}))
	if framed <= imageNode.HeuristicTokens {
		t.Fatalf("fixture: framed %d does not exceed the heuristic price %d", framed, imageNode.HeuristicTokens)
	}
	if framed >= imageNode.Tokens {
		t.Fatalf("fixture: framed %d does not sit below the routed price %d", framed, imageNode.Tokens)
	}

	result, err := bench.engine.CompactRegion(imageNode.Seq, imageNode.Seq,
		compaction.CompactionAgentContext{Session: s}, context.Background())
	if err != nil {
		t.Fatalf("compactRegion: %v", err)
	}
	if !reflect.DeepEqual(result.ShadowedSeqs, []session.SessionSeq{imageNode.Seq}) {
		t.Fatalf("shadowed seqs = %v", result.ShadowedSeqs)
	}
	if result.ShadowedTokenCount != float64(imageNode.HeuristicTokens) {
		t.Fatalf("shadowed token count = %v, want the heuristic price %d",
			result.ShadowedTokenCount, imageNode.HeuristicTokens)
	}
}

// TestTriggersPressureCompactionFromRoutedVisualTokens is DSH's `triggers
// pressure compaction from routed visual tokens and logs heuristic shadow
// prices`: the same history stays below the threshold without pricing, and the
// durable record still prices the shadowed span with the fixed heuristic.
func TestTriggersPressureCompactionFromRoutedVisualTokens(t *testing.T) {
	const visualTokens, imageText = 300, "request preview"
	priced := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "auto": false, "thresholdRatio": 0.8, "retainTokens": 350},
		windows: map[string]int{"mock": 1000},
		pricing: fixedImagePricing{visualTokens: visualTokens, text: imageText},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	neutral := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "auto": false, "thresholdRatio": 0.8, "retainTokens": 350},
		windows: map[string]int{"mock": 1000},
	})
	s := imageDenseSession(t)
	before, err := priced.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if before.TotalTokens < 800 {
		t.Fatalf("premise: routed pressure %d is below the 800-token threshold", before.TotalTokens)
	}
	unpricedResult, err := neutral.engine.CompactIfNeeded(compaction.CompactionAgentContext{Session: s},
		compaction.TriggerPressure, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if unpricedResult != nil {
		t.Fatal("compacted below the threshold without pricing")
	}

	result, err := priced.engine.CompactIfNeeded(compaction.CompactionAgentContext{Session: s},
		compaction.TriggerPressure, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		t.Fatal("routed visual tokens did not trigger pressure compaction")
	}
	var summary *session.SessionEvent
	for index := range s.Events() {
		if s.Events()[index].Type == compaction.EventSummary {
			summary = &s.Events()[index]
		}
	}
	if summary == nil {
		t.Fatalf("no compaction summary (%v)", eventTypes(s.Events()))
	}
	data, err := session.DecodeData[compaction.SummaryData](*summary)
	if err != nil {
		t.Fatal(err)
	}
	shadowedHeuristic := 0
	for _, node := range before.Nodes {
		if slicesContainsSeq(result.ShadowedSeqs, node.Seq) {
			shadowedHeuristic += node.HeuristicTokens
		}
	}
	if data.ShadowedTokenCount != float64(shadowedHeuristic) {
		t.Fatalf("logged shadowed price = %v, want the heuristic sum %d", data.ShadowedTokenCount, shadowedHeuristic)
	}
}

// slicesContainsSeq reports whether one seq list contains seq.
func slicesContainsSeq(seqs []session.SessionSeq, seq session.SessionSeq) bool {
	for _, candidate := range seqs {
		if candidate == seq {
			return true
		}
	}
	return false
}

// TestPreservesTheNewestWholeToolCallPairDuringForcedOverflow is DSH's
// `preserves the newest whole tool-call/result pair during forced overflow
// compaction`: the forced reduction rounds its cut head-ward so the newest pair
// survives balanced.
func TestPreservesTheNewestWholeToolCallPairDuringForcedOverflow(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 1, "retainTokens": 90},
		windows: map[string]int{"mock": 10000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("small checkpoint")),
		},
	})
	agent := bench.create(t, "overflow-newest-pair")
	seedToolConversation(t, agent, 3, 300)
	nodes := agent.Session().Surface().Nodes()
	if len(nodes) < 2 {
		t.Fatalf("surface nodes = %v", nodes)
	}
	newestAssistant, newestResult := nodes[len(nodes)-2], nodes[len(nodes)-1]

	if !dispatchOverflow(t, bench, agent, overflowFailure("provider overflow"), nil, nil) {
		t.Fatal("the forced overflow did not recover")
	}
	current := agent.Session().Surface().Nodes()
	if !slicesContainsSeq(current, newestAssistant) || !slicesContainsSeq(current, newestResult) {
		t.Fatalf("the newest tool pair was shadowed (surface %v)", current)
	}
	if ok, err := compaction.ToolPairingBalancedBefore(agent.Session(), newestAssistant); err != nil || !ok {
		t.Fatalf("pairing before the newest assistant = %v, %v", ok, err)
	}
	if ok, err := compaction.ToolPairingBalancedAfter(agent.Session(), newestResult); err != nil || !ok {
		t.Fatalf("pairing after the newest result = %v, %v", ok, err)
	}
}

// imageDenseSessionOfTurns is the DSH `imageConversation(turns)` fixture on a
// bare session.
func imageDenseSessionOfTurns(t *testing.T, turns int) *session.Session {
	t.Helper()
	s, err := session.NewSession("image-density", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for turn := 1; turn <= turns; turn++ {
		label := "shot-" + itoa(turn)
		attachmentID := "sha256:" + strings.Repeat(itoa(turn), 8)
		ref := llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID(attachmentID), MediaType: "image/png",
			Bytes: 2048, Width: 800, Height: 800, Name: &label}
		appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
		appendSessionEvent(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{
			llm.TextBlock("image turn " + itoa(turn)), llm.ImageBlock(ref),
		}, llm.MessageSource{Kind: llm.SourceUser}), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil)
		if turn == 1 {
			appendSessionEvent(t, s, session.EventRequestHeader, session.RequestHeaderData{
				Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}},
				Reason: session.HeaderInitial,
			}, nil)
		}
		appendSessionEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("ok " + itoa(turn))},
				llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
		appendSessionEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	}
	appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turns + 1}, nil)
	return s
}
