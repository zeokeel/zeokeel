// Port of DSH packages/llm/token-meter/tests/token-meter.spec.ts.

package tokenmeter

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestRejectsStaleOrUnknownConfigKeys(t *testing.T) {
	for _, key := range []string{"models", "contextWindow", "contextWidow"} {
		ctx := newTestContext(t)
		// DSH constructs the service directly, so the constructor itself
		// rejects unknown keys before any projection registration.
		err := (Plugin{}).Activate(ctx, map[string]any{key: map[string]any{}})
		if err == nil {
			t.Fatalf("config key %q was accepted", key)
		}
		if !strings.Contains(err.Error(), `TokenMeterConfig: unknown key "`+key+`"`) {
			t.Fatalf("unexpected error for %q: %v", key, err)
		}
	}
}

func TestRegistersAndUnregistersTokenMeterWithItsFiber(t *testing.T) {
	ctx := newTestContext(t)
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("tokenMeter registered before its plugin")
	}
	mustPlugin(t, ctx, session.Plugin{})
	mustPlugin(t, ctx, sp.Plugin{})
	fiber := mustPlugin(t, ctx, Plugin{})
	meter, ok := ctx.Get(Key)
	if !ok || meter == nil {
		t.Fatal("tokenMeter is not provided")
	}
	store, _ := ctx.Get(session.Key)
	registry, _ := ctx.Get(sp.Key)
	s, err := store.Create(ctx, "registers", nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, sortedKeys(rows), []string{KeyContextBreakdown, KeyContextPressure, KeyTokenMeasurement, KeyTokenUsage})

	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("tokenMeter survived its fiber")
	}
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	// The released units keep their last rows and fold no event after the unload.
	after, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, jsonOf(t, after), jsonOf(t, rows))
	other, err := store.Create(ctx, "registers-other", nil)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := registry.Checkpoint(other)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(empty), 0)
}

func TestPricesEveryBuiltInContentShape(t *testing.T) {
	message := llm.CreateAssistantMessage([]llm.ContentBlock{
		llm.TextBlock("abcd"),
		llm.ReasoningBlock("ab"),
		llm.ToolCallBlock("c", "read", `{"x":1}`),
		llm.TextBlock("xy"),
		{Type: "future-block", Raw: json.RawMessage(`{"type":"future-block","payload":"abcd"}`)},
	}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	if got := EstimateMessage(message); got <= 30 {
		t.Fatalf("merge-extended content priced %d, want > 30", got)
	}
	eq(t, EstimateMessage(textMessage("abcd", llm.RoleUser)), 9)
}

func TestEmptyMeasurementIsDetachedAndZeroed(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "empty", nil)
	result := mustMeasure(t, h.meter, s, nil)
	eq(t, result, TokenMeasurement{
		LogRevision: 0,
		Baseline:    TokenMeasurementBaseline{Kind: BaselineNone},
		Nodes:       []TokenSurfaceNode{},
	})
	eq(t, surfaceTotal(result), result.SurfaceTokens)
}

func TestEarlierSnapshotStaysDetachedFromLaterReplay(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "detached", nil)
	appendUser(t, s, "first")
	snapshot := mustMeasure(t, h.meter, s, nil)
	eq(t, surfaceTotal(snapshot), snapshot.SurfaceTokens)
	eq(t, snapshot.LogRevision, session.SessionLogOffset(1))

	appendUser(t, s, "second")
	advanced := mustMeasure(t, h.meter, s, nil)
	eq(t, advanced.LogRevision, session.SessionLogOffset(2))
	eq(t, len(advanced.Nodes), 2)
	eq(t, surfaceTotal(advanced), advanced.SurfaceTokens)
	eq(t, snapshot.LogRevision, session.SessionLogOffset(1))
	eq(t, len(snapshot.Nodes), 1)
}

func TestPricesToolsSystemNodeAndSurfaceWithoutReusableUsage(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "heuristic", nil)
	appendSystem(t, s, "system")
	appendUser(t, s, "question")
	value := header("mock", "deepseek-v4-flash")
	value.Tools = []llm.ToolSchema{readTool()}
	appendHeader(t, s, value)

	result := mustMeasure(t, h.meter, s, nil)
	eq(t, result.Baseline.Kind, BaselineEstimated)
	if result.TotalTokens <= result.SurfaceTokens {
		t.Fatalf("total %d is not above surface %d", result.TotalTokens, result.SurfaceTokens)
	}
	eq(t, result.LogRevision, s.Seq())
	eq(t, surfaceTotal(result), result.SurfaceTokens)
}

func TestPricesSystemNodeAsSurfaceZeroAndFollowsReplacement(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "system-node", nil)
	first := appendSystem(t, s, "You are terse.")
	question := textMessage("question", llm.RoleUser)
	appendUser(t, s, "question")

	before := mustMeasure(t, h.meter, s, nil)
	// 'You are terse.' prices to 8 (4 text + 4 role) with no block overhead.
	eq(t, before.Nodes[0], TokenSurfaceNode{Seq: first, Tokens: 8, HeuristicTokens: 8})
	eq(t, before.SurfaceTokens, 8+EstimateMessage(question))
	eq(t, surfaceTotal(before), before.SurfaceTokens)

	longer := "You are terse and answer in one line."
	second := replaceSystem(t, s, first, longer)
	replaced := mustMeasure(t, h.meter, s, nil)
	eq(t, len(replaced.Nodes), 2)
	eq(t, replaced.Nodes[0], TokenSurfaceNode{Seq: second, Tokens: ceilDiv4(utf16Len(longer)) + 4, HeuristicTokens: ceilDiv4(utf16Len(longer)) + 4})
	eq(t, surfaceTotal(replaced), replaced.SurfaceTokens)

	// An empty prompt keeps the head position at zero price.
	cleared := replaceSystem(t, s, second, "")
	emptied := mustMeasure(t, h.meter, s, nil)
	eq(t, emptied.Nodes[0], TokenSurfaceNode{Seq: cleared, Tokens: 0, HeuristicTokens: 0})
	eq(t, emptied.SurfaceTokens, EstimateMessage(question))
}

func TestKeepsRequestHeaderOverridesOutOfTheReturnedSurface(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "override-surface", nil)
	appendUser(t, s, "question")

	logged := mustMeasure(t, h.meter, s, nil)
	override := header("mock", "another-model")
	override.Tools = []llm.ToolSchema{{
		Name: "read", Description: strings.Repeat("large override ", 100), Parameters: json.RawMessage(`{"type":"object"}`),
	}}
	overridden := mustMeasure(t, h.meter, s, &override)
	if overridden.TotalTokens <= logged.TotalTokens {
		t.Fatalf("override did not raise the total: %d <= %d", overridden.TotalTokens, logged.TotalTokens)
	}
	eq(t, overridden.SurfaceTokens, logged.SurfaceTokens)
	eq(t, overridden.Nodes, logged.Nodes)
	eq(t, surfaceTotal(overridden), overridden.SurfaceTokens)
}

func TestUsesDisjointProviderUsageAndSignedDurableOutputRewrites(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "usage", nil)
	appendUser(t, s, "before")
	usageValue := llm.TokenUsage{
		InputTokens: 20, OutputTokens: 7, CacheReadTokens: intp(3), CacheWriteTokens: intp(4), ReasoningTokens: intp(6),
	}
	appendSuccessfulCall(t, s, header("mock", "deepseek-v4-flash"), successfulCallOptions{
		ProviderText: "short", DurableText: "a much longer rewritten durable assistant answer", Usage: &usageValue,
	})
	result := mustMeasure(t, h.meter, s, nil)
	eq(t, result.Baseline.Kind, BaselineUsage)
	eq(t, result.Baseline.Tokens, 34)
	if result.SurfaceDeltaTokens <= 0 {
		t.Fatalf("surface delta %d is not positive", result.SurfaceDeltaTokens)
	}
	eq(t, result.TotalTokens, 34+result.SurfaceDeltaTokens)
	var recorded llm.TokenUsage
	if err := json.Unmarshal(result.Baseline.Usage, &recorded); err != nil {
		t.Fatal(err)
	}
	eq(t, recorded.InputTokens, 20)
}

func TestSelectsHeuristicAnchorWhenUsageUndercutsItsScale(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "low-usage-anchor", nil)
	appendSystem(t, s, "system context")
	small := llm.TokenUsage{InputTokens: 20, OutputTokens: 7}
	appendSuccessfulCall(t, s, header("mock", "deepseek-v4-flash"), successfulCallOptions{
		ProviderText: strings.Repeat("abcd", 512), Usage: &small,
	})
	anchored := mustMeasure(t, h.meter, s, nil)
	eq(t, anchored.Baseline.Kind, BaselineEstimated)

	assistant := anchored.Nodes[1].Seq
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("short")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(assistant, assistant), SourceEventSeqs: []session.SessionSeq{assistant},
	})
	shrunken := mustMeasure(t, h.meter, s, nil)
	if 27+shrunken.SurfaceDeltaTokens >= 0 {
		t.Fatalf("expected a negative signed delta, got %d", shrunken.SurfaceDeltaTokens)
	}
	if shrunken.TotalTokens <= 0 {
		t.Fatalf("total collapsed to %d", shrunken.TotalTokens)
	}
	other := header("mock", "different-model")
	eq(t, shrunken.TotalTokens, mustMeasure(t, h.meter, s, &other).TotalTokens)
}

func TestUsesEstimatedAnchorWhenProviderUsageIsAbsent(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "missing-usage", nil)
	appendSuccessfulCall(t, s, header("mock", "deepseek-v4-flash"), successfulCallOptions{ProviderText: "provider", DurableText: "rewritten"})
	anchored := mustMeasure(t, h.meter, s, nil)
	eq(t, anchored.Baseline.Kind, BaselineEstimated)
	eq(t, anchored.SurfaceDeltaTokens, 0)
	appendUser(t, s, "later")
	advanced := mustMeasure(t, h.meter, s, nil)
	if advanced.SurfaceDeltaTokens <= 0 {
		t.Fatalf("surface delta %d is not positive", advanced.SurfaceDeltaTokens)
	}
}

func TestKeepsOnlyTheLatestSuccessfulAnchorAcrossModelSwitches(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "switch", nil)
	alpha := header("mock", "alpha")
	alpha.Tools = []llm.ToolSchema{readTool()}
	usageAlpha := usage(nil)
	appendSuccessfulCall(t, s, alpha, successfulCallOptions{Usage: &usageAlpha, ProviderText: "alpha"})
	eq(t, mustMeasure(t, h.meter, s, nil).Baseline.Tokens, 120)
	eq(t, mustMeasure(t, h.meter, s, nil).Baseline.Kind, BaselineUsage)

	betaUsage := llm.TokenUsage{InputTokens: 100, OutputTokens: 50}
	appendSuccessfulCall(t, s, header("mock", "beta"), successfulCallOptions{
		Turn: 1, Step: 2, Usage: &betaUsage, ProviderText: "beta response",
	})
	eq(t, mustMeasure(t, h.meter, s, nil).Baseline.Tokens, 150)

	appendHeader(t, s, alpha)
	switchedBack := mustMeasure(t, h.meter, s, nil)
	eq(t, switchedBack.Baseline.Kind, BaselineEstimated)
	eq(t, switchedBack.SurfaceDeltaTokens, 0)
}

func TestInvalidatesUsageForEnvelopeChangeOrExplicitOverride(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "envelope", nil)
	anchoredHeader := header("mock", "deepseek-v4-flash")
	usageValue := usage(nil)
	appendSuccessfulCall(t, s, anchoredHeader, successfulCallOptions{Usage: &usageValue})

	bare := anchoredHeader
	bare.Tools = []llm.ToolSchema{}
	eq(t, mustMeasure(t, h.meter, s, &bare).Baseline.Kind, BaselineUsage)
	otherModel := header("mock", "deepseek-v4-pro")
	eq(t, mustMeasure(t, h.meter, s, &otherModel).Baseline.Kind, BaselineEstimated)
	temperature := anchoredHeader
	temperature.Config.Temperature = floatp(0.2)
	eq(t, mustMeasure(t, h.meter, s, &temperature).Baseline.Kind, BaselineEstimated)
	withTools := anchoredHeader
	withTools.Tools = []llm.ToolSchema{readTool()}
	eq(t, mustMeasure(t, h.meter, s, &withTools).Baseline.Kind, BaselineEstimated)
}

func TestFoldsTheLatestFullHeaderSnapshotIntoTheEffectiveEnvelope(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "header-snapshot", nil)
	appendHeader(t, s, header("mock", "deepseek-v4-flash"))
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{
		Header: header("mock", "deepseek-v4-pro"), Reason: session.HeaderChange,
	}, nil)
	result := mustMeasure(t, h.meter, s, nil)
	eq(t, result.Baseline.Kind, BaselineEstimated)
	eq(t, result.LogRevision, session.SessionLogOffset(2))
}

func TestReplaysSeededAppendAndReplaceOperationsWithSignedDeltas(t *testing.T) {
	h := newHarness(t)
	original := detached(t, "surface-original", nil)
	usageValue := usage(nil)
	appendSuccessfulCall(t, original, header("mock", "deepseek-v4-flash"), successfulCallOptions{
		Usage: &usageValue, ProviderText: strings.Repeat("long provider answer ", 100),
	})
	appendUser(t, original, "new tail")

	seeded := detached(t, "surface-seeded", original.Events())
	before := mustMeasure(t, h.meter, seeded, nil)
	eq(t, len(before.Nodes), 2)
	if before.SurfaceDeltaTokens <= 0 {
		t.Fatalf("delta %d is not positive", before.SurfaceDeltaTokens)
	}
	eq(t, surfaceTotal(before), before.SurfaceTokens)

	first := seeded.Surface().Nodes()[0]
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("replacement")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, seeded, session.EventUserMessage, message, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(first, first), SourceEventSeqs: []session.SessionSeq{first},
	})
	after := mustMeasure(t, h.meter, seeded, nil)
	eq(t, len(after.Nodes), 2)
	eq(t, after.Nodes[0].Seq, session.SessionSeq(int(seeded.Seq())-1))
	eq(t, after.LogRevision, seeded.Seq())
	if after.SurfaceDeltaTokens >= 0 {
		t.Fatalf("delta %d is not negative", after.SurfaceDeltaTokens)
	}
	eq(t, surfaceTotal(after), after.SurfaceTokens)
	eq(t, len(before.Nodes), 2)
	// The earlier snapshot still reports the log it measured: seed + boundary.
	eq(t, before.LogRevision, session.SessionLogOffset(len(original.Events())+1))
}

func TestPricesAnEmptyAssistantSurfaceAnchorAsZero(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "empty-assistant", nil)
	appendSuccessfulCall(t, s, header("mock", "deepseek-v4-flash"), successfulCallOptions{AllowEmpty: true})
	measurement := mustMeasure(t, h.meter, s, nil)
	graph := s.Events()
	assistant := session.SessionSeq(0)
	for _, event := range graph {
		if event.Type == session.EventAssistantMessage {
			assistant = event.Seq
		}
	}
	eq(t, measurement.Nodes, []TokenSurfaceNode{{Seq: assistant}})
	eq(t, measurement.SurfaceTokens, 0)
	eq(t, surfaceTotal(measurement), measurement.SurfaceTokens)
}

func TestRejectsAnAssistantWithoutItsStepBoundaryTransactionally(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "bad-step", nil)
	appendHeader(t, s, header("mock", "deepseek-v4-flash"))
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("bad")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "deepseek-v4-flash"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})

	expectRepeatedFailure(t, h.meter, s, "no matching step/start")
}

func TestLeavesThePricedSurfaceUncommittedWhenValidationRejects(t *testing.T) {
	h := newHarness(t)
	s := detached(t, "bad-step-surface", nil)
	appendHeader(t, s, header("mock", "deepseek-v4-flash"))
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("planned but never committed")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "deepseek-v4-flash"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})

	expectRepeatedFailure(t, h.meter, s, "no matching step/start")
	state := h.meter.stateOf(s)
	if state == nil {
		t.Fatal("missing replay state")
	}
	eq(t, len(state.Surface), 0)
}

func TestClearsCompletedStepBoundariesAndRejectsOverlappingOrLateSteps(t *testing.T) {
	h := newHarness(t)
	overlapping := detached(t, "overlapping-step", nil)
	mustAppend(t, overlapping, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	mustAppend(t, overlapping, session.EventStepStart, session.StepData{Turn: 1, Step: 2}, nil)
	expectRepeatedFailure(t, h.meter, overlapping, "arrived before turn 1/step 1 ended")

	late := detached(t, "late-assistant", nil)
	mustAppend(t, late, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	appendHeader(t, late, header("mock", "deepseek-v4-flash"))
	mustAppend(t, late, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	mustAppend(t, late, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage(nil, llm.AssistantProviderMetadata{Provider: "mock", Model: "deepseek-v4-flash"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	expectRepeatedFailure(t, h.meter, late, "no matching step/start")

	mismatched := detached(t, "mismatched-end", nil)
	mustAppend(t, mismatched, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	mustAppend(t, mismatched, session.EventStepEnd, session.StepData{Turn: 1, Step: 2}, nil)
	expectRepeatedFailure(t, h.meter, mismatched, "step/end at seq 1 has no matching step/start")
}

func TestDoesNotPartiallyApplyAMalformedAssistantReplacement(t *testing.T) {
	// DSH injects a corrupt durable event past the append boundary; the Go
	// session refuses to hold such a log, so the same plan/commit invariant is
	// asserted on the fold itself (the malformed step boundary case is covered
	// by TestLeavesThePricedSurfaceUncommittedWhenValidationRejects).
	nodes := []MeterSurfaceNode{{Seq: 0, HeuristicTokens: 9}}
	event := eventValue(t, `{"type":"assistant/message","seq":3,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},
		"data":{"turn":1,"step":1,"stream":[],"message":{"id":"m","role":"assistant","content":[{"type":"text","text":"replacement"}],
		"source":{"kind":"model","provider":"mock","model":"mock"}}}}`)
	plan, err := PlanSurfaceTokens(nodes, event)
	if err != nil {
		t.Fatalf("plan failed: %v", err)
	}
	// Planning is read-only: the caller's surface is untouched until the
	// measurement validation passes and the commit runs.
	eq(t, nodes, []MeterSurfaceNode{{Seq: 0, HeuristicTokens: 9}})
	eq(t, plan.DeltaTokens, EstimateMessage(textMessage("replacement", llm.RoleAssistant))-9)
	if _, err := AdvanceMeasurement(&MeasurementState{}, event); err == nil {
		t.Fatal("advanceMeasurement accepted an assistant message without a step/start")
	}
	eq(t, nodes, []MeterSurfaceNode{{Seq: 0, HeuristicTokens: 9}})
}

func TestRejectsCorruptReplacementRanges(t *testing.T) {
	// A replace naming a seq absent from the surface is log corruption that the
	// Go session already refuses at append/load; the fold reports it the same
	// way DSH does when such a log is replayed.
	nodes := []MeterSurfaceNode{{Seq: 0, HeuristicTokens: 9}}
	event := eventValue(t, `{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":99,"endSeq":99},
		"sourceEventSeqs":[0],"data":{"id":"m","role":"user","content":[{"type":"text","text":"bad"}],"source":{"kind":"user"}}}`)
	_, err := PlanSurfaceTokens(nodes, event)
	if err == nil || !strings.Contains(err.Error(), "invalid current range") {
		t.Fatalf("expected an invalid-range error, got %v", err)
	}
	eq(t, nodes, []MeterSurfaceNode{{Seq: 0, HeuristicTokens: 9}})
}

func TestEarlierReaderCatchUpAndEagerObservation(t *testing.T) {
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	var active *TokenMeter
	revisions := []session.SessionLogOffset{}
	if _, err := session.OnEvent(ctx, func(s *session.Session, _ session.SessionEvent) {
		if active == nil {
			return
		}
		measurement, err := active.Measure(s, nil)
		if err == nil {
			revisions = append(revisions, measurement.LogRevision)
		}
	}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, ctx, Plugin{})
	active, _ = ctx.Get(Key)
	s, err := store.Create(ctx, "listener-order", &session.CreateSessionOptions{
		Seed: []session.SessionEvent{eventValue(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := active.Measure(s, nil); err != nil {
		t.Fatal(err)
	}
	appendUser(t, s, "one")
	// Seed, end-seed, then one live append: only the last event published.
	eq(t, revisions, []session.SessionLogOffset{session.SessionLogOffset(len(s.Events()))})
	last, err := active.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, last.LogRevision, session.SessionLogOffset(len(s.Events())))
}

// --- helpers ---

func readTool() llm.ToolSchema {
	return llm.ToolSchema{Name: "read", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func floatp(value float64) *float64 { return &value }

func sortedKeys(rows map[string]sp.ProjectionCheckpointRow) []string {
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	// The DSH assertion sorts; insert-sort keeps this dependency-free.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
