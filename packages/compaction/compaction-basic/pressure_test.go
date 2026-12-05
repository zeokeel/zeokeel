// Port of the `pressure measurement and retention` and `optional model-free
// tool-result pruning` cases of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts that the
// region suite cannot reach: the priced pressure gate, the model-free prune
// pass, the convergence loop, and per-route capacity re-resolution.

package compactionbasic

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	compactiontoolresultpruner "github.com/zeokeel/zeokeel/packages/compaction/compaction-tool-result-pruner"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// compactIfNeeded runs one automatic trigger against a real agent's session.
func compactIfNeeded(t *testing.T, bench *basicBench, agent coreagent.Agent, trigger compaction.CompactionTrigger) *compaction.CompactionResult {
	t.Helper()
	result, err := bench.engine.CompactIfNeeded(compaction.CompactionAgentContext{
		Session: agent.Session(),
		Options: compaction.CompactionAgentOptions{Provider: "mock", Model: "mock"},
	}, trigger, context.Background())
	if err != nil {
		t.Fatalf("compactIfNeeded(%s): %v", trigger, err)
	}
	return result
}

// appendRequestHeader records one durable request envelope.
func appendRequestHeader(t *testing.T, agent coreagent.Agent, provider, model string, reason session.RequestHeaderReason) {
	t.Helper()
	appendSessionEvent(t, agent.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: provider, Model: model}},
		Reason: reason,
	}, nil)
}

// seedToolConversation appends DSH's `toolConversation()` fixture: closed tool
// turns (an over-budget result each) followed by one open turn.
func seedToolConversation(t *testing.T, agent coreagent.Agent, turns int, resultChars int) {
	t.Helper()
	s := agent.Session()
	for turn := 1; turn <= turns; turn++ {
		callID := llm.ToolCallID("call-" + itoa(turn))
		appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
		appendSessionEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(strings.Repeat("request ", 300))}, llm.MessageSource{Kind: llm.SourceUser}),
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
			Message: llm.CreateAssistantMessage([]llm.ContentBlock{
				llm.TextBlock(strings.Repeat("calling ", 300)), llm.ToolCallBlock(callID, "read", "{}"),
			}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventToolCall, session.ToolCallData{Turn: turn, Step: 1, CallID: callID, Name: "read", Arguments: "{}"}, nil)
		appendSessionEvent(t, s, session.EventToolResult, session.ToolResultData{
			Turn: turn, Step: 1,
			Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
				CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("result ", resultChars))},
			}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendSessionEvent(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
		appendSessionEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	}
	appendSessionEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turns + 1}, nil)
}

// wroteSummary reports whether the adapter was asked to summarize.
func wroteSummary(bench *basicBench) int {
	total := 0
	for _, request := range bench.adapter.Requests() {
		if request.Purpose == LlmRequestPurposeCompaction {
			total++
		}
	}
	return total
}

// summarizedText flattens every text fragment of one summarization request.
func summarizedText(request *llm.GenerateOptions) string {
	var text strings.Builder
	for _, message := range request.Messages {
		for _, block := range message.Content {
			text.WriteString(block.Text)
			text.WriteString("\n")
		}
	}
	return text.String()
}

// TestMetersAnUnlistedModelWhenItsProviderSuppliesContext is DSH's `meters an
// unlisted model when its provider adapter supplies context metadata`.
func TestMetersAnUnlistedModelWhenItsProviderSuppliesContext(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
		windows:   map[string]int{"unlisted-provider": 1000},
		providers: []string{"mock", "unlisted-provider"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "unlisted-model")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	appendRequestHeader(t, agent, "unlisted-provider", "unlisted-model", session.HeaderResume)

	result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure)
	if result == nil {
		t.Fatal("an unlisted model with adapter context metadata did not compact")
	}
	if got := wroteSummary(bench); got != 1 {
		t.Fatalf("summarization requests = %d", got)
	}
	// The summary uses the route that last answered, not the unlisted probe.
	if request := bench.adapter.Requests()[0]; request.Provider != "mock" || request.Model != "mock" {
		t.Fatalf("summary route = %s/%s", request.Provider, request.Model)
	}
}

// TestReResolvesCapacityAfterASameIDProviderSwitch is DSH's `re-resolves
// capacity after a same-model-id provider switch in one session`.
func TestReResolvesCapacityAfterASameIDProviderSwitch(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainRatio": 0.1},
		windows:   map[string]int{"large": 10000, "small": 1000},
		providers: []string{"mock", "large", "small"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "provider-switch")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	appendRequestHeader(t, agent, "large", "shared-id", session.HeaderResume)
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted below the large provider's threshold")
	}
	// The same model id resolves its capacity through the new provider.
	appendRequestHeader(t, agent, "small", "shared-id", session.HeaderChange)
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("did not re-resolve capacity after the provider switch")
	}
	if got := wroteSummary(bench); got != 1 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestGatesPressureOnTheRoutedReserveAndReportsMissingCapacity is DSH's
// `requires capacity only for proactive pressure, not provider-confirmed
// overflow` plus the reserve gate.
func TestGatesPressureOnTheRoutedReserveAndReportsMissingCapacity(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:    map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainRatio": 0.1},
		providers: []string{"mock", "unknown-context"},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "reserve-gate")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	// No declared capacity: proactive pressure reports it, overflow does not.
	appendRequestHeader(t, agent, "unknown-context", "model", session.HeaderResume)
	_, err := bench.engine.CompactIfNeeded(compaction.CompactionAgentContext{Session: agent.Session()},
		compaction.TriggerPressure, context.Background())
	var configError *TargetPressureConfigError
	if !errors.As(err, &configError) || configError.TargetKey != "unknown-context/model" {
		t.Fatalf("pressure without capacity = %v", err)
	}
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerContextOverflow); result == nil {
		t.Fatal("provider-confirmed overflow needed capacity metadata")
	}
}

// TestBoundsRetriesWhenAShrinkingCheckpointRemainsAboveThreshold is DSH's
// `bounds retries when a shrinking checkpoint remains above threshold`.
func TestBoundsRetriesWhenAShrinkingCheckpointRemainsAboveThreshold(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "compactionRetries": 0, "thresholdRatio": 0.25, "retainTokens": 180},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("shrink")),
		},
	})
	agent := bench.create(t, "convergence")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")

	_, err := bench.engine.CompactIfNeeded(compaction.CompactionAgentContext{Session: agent.Session()},
		compaction.TriggerPressure, context.Background())
	if err == nil || !strings.Contains(err.Error(), "still above threshold after 1 compaction attempts") {
		t.Fatalf("convergence bound = %v", err)
	}
	if got := wroteSummary(bench); got != 1 {
		t.Fatalf("attempts = %d", got)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventEnd); got != 1 {
		t.Fatalf("closed attempts = %d", got)
	}
}

// TestDoesNotPruneBelowPressure is DSH's `does not prune a below-pressure
// session opportunistically`.
func TestDoesNotPruneBelowPressure(t *testing.T) {
	bench := bootBench(t, benchConfig{
		before:  []benchPlugin{{plugin: &compactiontoolresultpruner.Plugin{}, config: map[string]any{"thresholdChars": 100, "headChars": 20, "tailChars": 10}}},
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainTokens": 100},
		windows: map[string]int{"mock": 10000},
	})
	agent := bench.create(t, "prune-below")
	seedOversizedToolResult(t, agent, 3000, false)

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted below pressure")
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("pruned opportunistically: generation %d", generation)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestSkipsSummarizationWhenPruningAloneClearsPressure is DSH's `skips LLM
// summarization when pruning alone clears pressure`.
func TestSkipsSummarizationWhenPruningAloneClearsPressure(t *testing.T) {
	bench := bootBench(t, benchConfig{
		before:  []benchPlugin{{plugin: &compactiontoolresultpruner.Plugin{}, config: map[string]any{"thresholdChars": 100, "headChars": 20, "tailChars": 10}}},
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 50},
		windows: map[string]int{"mock": 1000},
	})
	agent := bench.create(t, "prune-clears")
	seedOversizedToolResult(t, agent, 3000, false)
	before, err := bench.meter.Measure(agent.Session(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if before.TotalTokens < 500 {
		t.Fatalf("premise: pressure %d is already below the 500-token threshold", before.TotalTokens)
	}

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result != nil {
		t.Fatal("summarized despite pruning clearing pressure")
	}
	after, err := bench.meter.Measure(agent.Session(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if after.TotalTokens >= 500 {
		t.Fatalf("pruning left %d tokens of pressure", after.TotalTokens)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
	if generation := agent.Session().Surface().ReplaceGeneration(); generation != 1 {
		t.Fatalf("replace generation = %d", generation)
	}
}

// TestSummarizesThePrunedSurfaceWhenPruningIsInsufficient is DSH's `summarizes
// the pruned surface when pruning is insufficient`.
func TestSummarizesThePrunedSurfaceWhenPruningIsInsufficient(t *testing.T) {
	bench := bootBench(t, benchConfig{
		before:  []benchPlugin{{plugin: &compactiontoolresultpruner.Plugin{}, config: map[string]any{"thresholdChars": 100, "headChars": 20, "tailChars": 10}}},
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 50},
		windows: map[string]int{"mock": 2000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "prune-insufficient")
	seedToolConversation(t, agent, 3, 300)

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("no summary after insufficient pruning")
	}
	requests := bench.adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("summarization requests = %d", len(requests))
	}
	text := summarizedText(requests[0])
	if !strings.Contains(text, "tool result middle pruned") {
		t.Fatalf("the summary input was not the pruned surface: %q", text)
	}
	if strings.Contains(text, strings.Repeat("result ", 300)) {
		t.Fatal("the summary input still holds the original over-budget result")
	}
}

// TestPreStepSkipsAnAlreadyCancelledStep is DSH's `skips pre-step pressure when
// the step signal is already aborted`.
func TestPreStepSkipsAnAlreadyCancelledStep(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
		windows: map[string]int{"mock": 1000},
	})
	agent := bench.create(t, "pre-step-aborted")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	decision := dispatchPreStep(t, bench, agent, cancelled)
	if decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("decision = %+v", decision)
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("cancelled step compacted: %v", eventTypes(agent.Session().Events()))
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestPreStepWarnsOncePerTargetAndContinues is DSH's `warns once per routed
// target when proactive pressure has no context metadata` and the retention
// variant: the step always continues.
func TestPreStepWarnsOncePerTargetAndContinues(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 500},
		windows: map[string]int{"mock": 1000},
	})
	agent := bench.create(t, "pre-step-warn")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	bench.root.LoggerService().ClearBuffer()

	for range 2 {
		if decision := dispatchPreStep(t, bench, agent, context.Background()); decision.Kind != coreagent.DecisionEnter {
			t.Fatalf("decision = %+v", decision)
		}
	}
	warnings := bench.warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "retainTokens (500) must be less than threshold tokens 500") {
		t.Fatalf("warnings = %v", warnings)
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("misconfigured pressure compacted: %v", eventTypes(agent.Session().Events()))
	}
}

// TestPreStepContinuesAfterAnOperationalFailure is DSH's `warns and continues
// after operational failures`.
func TestPreStepContinuesAfterAnOperationalFailure(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ThrowEntry(errors.New("temporary failure")),
		},
	})
	agent := bench.create(t, "pre-step-failure")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	bench.root.LoggerService().ClearBuffer()

	if decision := dispatchPreStep(t, bench, agent, context.Background()); decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("decision = %+v", decision)
	}
	if !slicesContainsWarn(bench.warnings(), "temporary failure") {
		t.Fatalf("warnings = %v", bench.warnings())
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventSummary); got != 0 {
		t.Fatalf("a failed summary was recorded: %d", got)
	}
}

// dispatchPreStep runs the real `agent/pre-step` waterfall for one proposed
// step on the agent's own route.
func dispatchPreStep(t *testing.T, bench *basicBench, agent coreagent.Agent, signal context.Context) coreagent.PreStepDecision {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(bench.root, agent, nil), signal,
		coreagent.EventPreStep, coreagent.PreStepPayload{
			Turn: 1, Step: 1, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"},
		}, func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}, nil
		})
	if err != nil {
		t.Fatalf("agent/pre-step: %v", err)
	}
	return decision
}

// TestPreStepWarnsOnceWithoutContextCapacity is DSH's `warns once per routed
// target when proactive pressure has no context metadata`.
func TestPreStepWarnsOnceWithoutContextCapacity(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin: map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
	})
	agent := bench.create(t, "pre-step-no-capacity")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	bench.root.LoggerService().ClearBuffer()

	for range 2 {
		if decision := dispatchPreStep(t, bench, agent, context.Background()); decision.Kind != coreagent.DecisionEnter {
			t.Fatalf("decision = %+v", decision)
		}
	}
	warnings := bench.warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "no context capacity for mock/mock") {
		t.Fatalf("warnings = %v", warnings)
	}
}

// TestPreStepWarnsOnceWhenTheOutputReserveExhaustsTheWindow is DSH's `warns once
// and continues when the output reserve is 1,000 / 1,500 for a 1,000-token
// window`.
func TestPreStepWarnsOnceWhenTheOutputReserveExhaustsTheWindow(t *testing.T) {
	for _, reserve := range []int{1000, 1500} {
		bench := bootBench(t, benchConfig{
			plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
			windows: map[string]int{"mock": 1000},
		})
		// The routed request reserves the adapter's own default output cap.
		bench.adapter.MockAdapter.DefaultMaxTokens = &reserve
		agent := bench.create(t, "pre-step-reserve")
		seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
		before := agent.Session().Events()
		bench.root.LoggerService().ClearBuffer()

		for range 2 {
			if decision := dispatchPreStep(t, bench, agent, context.Background()); decision.Kind != coreagent.DecisionEnter {
				t.Fatalf("reserve %d: decision = %+v", reserve, decision)
			}
		}
		warnings := bench.warnings()
		if len(warnings) != 1 || !strings.Contains(warnings[0], "reserves "+itoa(reserve)+" completion tokens") ||
			!strings.Contains(warnings[0], "configure the adapter model's contextWindow above the effective request maxTokens") {
			t.Fatalf("reserve %d: warnings = %v", reserve, warnings)
		}
		if got := len(agent.Session().Events()); got != len(before) {
			t.Fatalf("reserve %d: the session changed (%d -> %d events)", reserve, len(before), got)
		}
		if got := wroteSummary(bench); got != 0 {
			t.Fatalf("reserve %d: summarization requests = %d", reserve, got)
		}
	}
}

// TestSkipsPressureWithoutADurableRoutedModel is DSH's `skips when no durable
// routed model exists instead of using AgentOptions fallback`.
func TestSkipsPressureWithoutADurableRoutedModel(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 180},
		windows: map[string]int{"mock": 1000},
	})
	agent := bench.create(t, "headerless")
	appendSessionEvent(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	appendSessionEvent(t, agent.Session(), session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(strings.Repeat("history ", 400))}, llm.MessageSource{Kind: llm.SourceUser}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})

	result, err := bench.engine.CompactIfNeeded(compaction.CompactionAgentContext{
		Session: agent.Session(),
		Options: compaction.CompactionAgentOptions{Provider: "mock", Model: "mock"},
	}, compaction.TriggerPressure, context.Background())
	if err != nil || result != nil {
		t.Fatalf("headerless pressure = %+v, %v", result, err)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestGatesPressureOnTheRecordedOutputReserve is DSH's `gates pressure on the
// reserve the routed envelope records`.
func TestGatesPressureOnTheRecordedOutputReserve(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainRatio": 0.1},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "reserve-gate-header")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	measurement, err := bench.meter.Measure(agent.Session(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Premise: the reserve-free deployment stays below 80% of the window.
	if measurement.TotalTokens >= 800 {
		t.Fatalf("premise: measured pressure %d", measurement.TotalTokens)
	}
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted without a reserve")
	}
	// The recorded reservation lowers the threshold below the measured history.
	maxTokens := 1000 - measurement.TotalTokens + 1
	appendSessionEvent(t, agent.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock", MaxTokens: &maxTokens}},
		Reason: session.HeaderChange,
	}, nil)
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("the recorded output reserve did not gate pressure")
	}
}

// TestFallsBackToTheAdapterRequestCap is DSH's `falls back to the adapter
// request cap when the envelope records no reserve`.
func TestFallsBackToTheAdapterRequestCap(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainRatio": 0.1},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "reserve-gate-adapter")
	seedRoutedConversation(t, agent, 4, strings.Repeat("fixture ", 40), "")
	measurement, err := bench.meter.Measure(agent.Session(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if measurement.TotalTokens >= 800 {
		t.Fatalf("premise: measured pressure %d", measurement.TotalTokens)
	}
	reserve := 1000 - measurement.TotalTokens + 1
	bench.adapter.MockAdapter.DefaultMaxTokens = &reserve
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("the adapter request cap did not gate pressure")
	}
}

// TestCountsTheRoutedEnvelopeAndDeclinesWithoutARange is DSH's `counts the
// durable routed request envelope without putting it on the surface` plus
// `declines when envelope pressure is high but the surface has no compactable
// range`.
func TestCountsTheRoutedEnvelopeAndDeclinesWithoutARange(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.9, "retainTokens": 50},
		windows: map[string]int{"mock": 1000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	bulkTools := []llm.ToolSchema{{Name: "bulk", Description: strings.Repeat("s", 2000), Parameters: json.RawMessage(`{"type":"object"}`)}}
	agent := bench.create(t, "envelope-pressure")
	seedRoutedConversation(t, agent, 2, strings.Repeat("x", 600), "")
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted below threshold")
	}
	appendSessionEvent(t, agent.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}, Tools: bulkTools},
		Reason: session.HeaderResume,
	}, nil)
	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("the routed envelope did not add pressure")
	}

	// A high envelope price with nothing positional to shadow declines.
	empty := bench.create(t, "envelope-no-range")
	appendSessionEvent(t, empty.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	appendSessionEvent(t, empty.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}, Tools: bulkTools},
		Reason: session.HeaderInitial,
	}, nil)
	if result := compactIfNeeded(t, bench, empty, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted an empty surface")
	}
	retained := bench.create(t, "envelope-retained")
	seedRoutedConversation(t, retained, 1, "text", "")
	appendSessionEvent(t, retained.Session(), session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "mock", Model: "mock"}, Tools: bulkTools},
		Reason: session.HeaderResume,
	}, nil)
	if result := compactIfNeeded(t, bench, retained, compaction.TriggerPressure); result != nil {
		t.Fatal("compacted a fully retained surface")
	}
}

// jsonSchemaObject is DSH's `{ type: 'object' }` tool parameter schema.
func jsonSchemaObject() map[string]any { return map[string]any{"type": "object"} }

// TestRoundsARetentionCutHeadWard is DSH's `rounds a retention cut head-ward to
// preserve tool-call/result pairing`.
func TestRoundsARetentionCutHeadWard(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainTokens": 80},
		windows: map[string]int{"mock": 4000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "rounding")
	seedToolConversation(t, agent, 3, 300)

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatalf("no compaction (%v)", bench.warnings())
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[llm.ToolCallID]bool{}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockToolCall {
				seen[block.ID] = true
			}
		}
		if message.Role == llm.RoleTool && !seen[message.ToolCallID] {
			t.Fatalf("tool result %q lost its call", message.ToolCallID)
		}
	}
}

// TestDeclinesWhenRoundingWouldConsumeTheOnlyToolPair is DSH's `declines when
// rounding a cut would consume the only tool pair` and `declines forced
// overflow when the whole surface is one indivisible tool pair`.
func TestDeclinesWhenRoundingWouldConsumeTheOnlyToolPair(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.8, "retainTokens": 80},
		windows: map[string]int{"mock": 4000},
	})
	agent := bench.create(t, "one-tool-pair")
	appendSessionEvent(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	callID := llm.ToolCallID("only")
	appendSessionEvent(t, agent.Session(), session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	appendSessionEvent(t, agent.Session(), session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.ToolCallBlock(callID, "read", "{}")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendSessionEvent(t, agent.Session(), session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: callID, Name: "read", Arguments: "{}"}, nil)
	appendSessionEvent(t, agent.Session(), session.EventToolResult, session.ToolResultData{
		Turn: 1, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: callID, Content: []llm.ContentBlock{llm.TextBlock("result")},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendSessionEvent(t, agent.Session(), session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	generation := agent.Session().Surface().ReplaceGeneration()

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerContextOverflow); result != nil {
		t.Fatal("forced overflow consumed the only tool pair")
	}
	if got := agent.Session().Surface().ReplaceGeneration(); got != generation {
		t.Fatalf("replace generation = %d", got)
	}
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventStart); got != 0 {
		t.Fatalf("a bracket was opened for an indivisible surface: %d", got)
	}
}

// TestRetainsOriginalBehaviourWithoutThePruner is DSH's `retains the original
// compaction-basic behavior without the optional plugin`.
func TestRetainsOriginalBehaviourWithoutThePruner(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192, "thresholdRatio": 0.5, "retainTokens": 50},
		windows: map[string]int{"mock": 2000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "no-pruner")
	seedOversizedToolResult(t, agent, 3000, true)

	if result := compactIfNeeded(t, bench, agent, compaction.TriggerPressure); result == nil {
		t.Fatal("no summary without the pruner")
	}
	if got := wroteSummary(bench); got != 1 {
		t.Fatalf("summarization requests = %d", got)
	}
	var original *session.SessionEvent
	for index, event := range agent.Session().Events() {
		if event.Type == session.EventToolResult {
			original = &agent.Session().Events()[index]
			break
		}
	}
	if original == nil {
		t.Fatal("no tool result")
	}
	data, err := session.DecodeData[session.ToolResultData](*original)
	if err != nil {
		t.Fatal(err)
	}
	if data.Message.Content[0].Text != strings.Repeat("X", 3000) {
		t.Fatal("the original tool result was rewritten")
	}
	for _, event := range agent.Session().Events() {
		if event.Type == session.EventToolResult && event.SurfaceOp != nil && event.SurfaceOp.Replace {
			t.Fatal("a tool result replacement appeared")
		}
	}
}

// fixedImagePricing is DSH's `PricedContextAdapter`: every occurrence costs a
// fixed visual-token price and a fixed placeholder text.
type fixedImagePricing struct {
	visualTokens int
	text         string
}

// PriceImages prices every occurrence identically.
func (p fixedImagePricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	out := make([]llm.LlmImageRequestPrice, len(images))
	for index := range images {
		out[index] = llm.LlmImageRequestPrice{VisualTokens: p.visualTokens, Text: p.text}
	}
	return out
}

// TestSelectsAnImageDenseRangeOnlyWhenTheRoutePricesImages is DSH's `selects an
// image-dense range only when the routed price counts visual tokens`.
func TestSelectsAnImageDenseRangeOnlyWhenTheRoutePricesImages(t *testing.T) {
	const visualTokens, imageText = 300, "request preview"
	priced := bootBench(t, benchConfig{
		plugin:  map[string]any{"auto": false},
		windows: map[string]int{"mock": 1000},
		pricing: fixedImagePricing{visualTokens: visualTokens, text: imageText},
	})
	neutral := bootBench(t, benchConfig{
		plugin:  map[string]any{"auto": false},
		windows: map[string]int{"mock": 1000},
	})
	s := imageDenseSession(t)
	routed, err := priced.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	unpriced, err := neutral.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if routed.SurfaceTokens <= unpriced.SurfaceTokens+4*visualTokens-200 {
		t.Fatalf("routed surface %d, neutral %d", routed.SurfaceTokens, unpriced.SurfaceTokens)
	}
	if len(routed.Nodes) != len(unpriced.Nodes) {
		t.Fatalf("nodes %d vs %d", len(routed.Nodes), len(unpriced.Nodes))
	}
	for index := range routed.Nodes {
		if routed.Nodes[index].Seq != unpriced.Nodes[index].Seq {
			t.Fatalf("node %d seq %d vs %d", index, routed.Nodes[index].Seq, unpriced.Nodes[index].Seq)
		}
		if routed.Nodes[index].HeuristicTokens != unpriced.Nodes[index].Tokens {
			t.Fatalf("node %d heuristic %d vs neutral %d", index,
				routed.Nodes[index].HeuristicTokens, unpriced.Nodes[index].Tokens)
		}
	}
	// The same verbatim tail budget retains everything under the neutral
	// heuristic but forces a cut once visual tokens are counted.
	if _, _, ok, err := SelectCompactableRange(s, unpriced, 350); err != nil || ok {
		t.Fatalf("neutral range ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := SelectCompactableRange(s, routed, 350); err != nil || !ok {
		t.Fatalf("routed range ok=%v err=%v", ok, err)
	}
}

// imageDenseSession is DSH's `imageConversation(4)`.
func imageDenseSession(t *testing.T) *session.Session {
	t.Helper()
	return imageDenseSessionOfTurns(t, 4)
}
