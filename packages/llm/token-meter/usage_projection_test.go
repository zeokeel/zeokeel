// Port of DSH packages/llm/token-meter/tests/token-usage-projection.spec.ts.

package tokenmeter

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// startStep appends `step/start`.
func startStep(t *testing.T, s *session.Session, turn, step int) {
	t.Helper()
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: step}, nil)
}

// usageChunk logs one `assistant/attempt` carrying a single usage chunk.
func usageChunk(t *testing.T, s *session.Session, value llm.TokenUsage, turn, step int) session.SessionSeq {
	t.Helper()
	event := mustAppend(t, s, session.EventAssistantAttempt, session.AssistantAttemptData{
		Turn: turn, Step: step, Stream: chunkStream(llm.UsageChunk(value)),
	}, nil)
	return event.Seq
}

// finalUsage logs a final assistant message with usage plus `step/end`.
func finalUsage(t *testing.T, s *session.Session, value llm.TokenUsage, turn, step int) {
	t.Helper()
	message := llm.CreateAssistantMessage(nil, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: turn, Step: step, Stream: chunkStream(llm.UsageChunk(value)), Message: message, Usage: &value,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: step}, nil)
}

func TestTokenUsageServesZeroBucketsWithoutSamples(t *testing.T) {
	h := newHarness(t)
	eq(t, projectedTokenUsage(t, h, h.session), TokenUsageProjection{})
	mustAppend(t, h.session, "llm/retry-started", RetryStartedData{Turn: 1, Step: 1, Retry: 1}, nil)
	eq(t, projectedTokenUsage(t, h, h.session), TokenUsageProjection{})
}

func TestTokenUsageDoesNotCountAChunkAndIdenticalFinalUsageTwice(t *testing.T) {
	h := newHarness(t)
	changes := []any{}
	if _, err := h.reg.OnChanged(h.ctx, func(_ *session.Session, key sp.ProjectionKey, value any, _ session.SessionSeq) {
		if key == KeyTokenUsage {
			changes = append(changes, value)
		}
	}); err != nil {
		t.Fatal(err)
	}
	value := llm.TokenUsage{
		InputTokens: 10, OutputTokens: 4, CacheReadTokens: intp(7), CacheWriteTokens: intp(2), ReasoningTokens: intp(3),
	}
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, value, 1, 1)
	finalUsage(t, h.session, value, 1, 1)

	eq(t, projectedTokenUsage(t, h, h.session), TokenUsageProjection{
		UncachedInputTokens: 10, OutputTokens: 4, CacheReadTokens: 7, CacheWriteTokens: 2,
	})
	eq(t, len(changes), 1)
}

func TestTokenUsageReplacesAnEarlierSameStepChunkSample(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 10, OutputTokens: 2, CacheReadTokens: intp(3)}, 1, 1)
	finalUsage(t, h.session, llm.TokenUsage{
		InputTokens: 14, OutputTokens: 5, CacheReadTokens: intp(8), CacheWriteTokens: intp(1),
	}, 1, 1)
	eq(t, projectedTokenUsage(t, h, h.session), TokenUsageProjection{
		UncachedInputTokens: 14, OutputTokens: 5, CacheReadTokens: 8, CacheWriteTokens: 1,
	})
}

func TestTokenUsageAccumulatesRetriedAttempts(t *testing.T) {
	h := newHarness(t)
	s := h.session
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	startStep(t, s, 1, 1)
	usageChunk(t, s, llm.TokenUsage{InputTokens: 10, OutputTokens: 2, CacheReadTokens: intp(3)}, 1, 1)
	failure := llm.LlmFailure{Code: "RATE_LIMIT", Message: "busy"}
	mustAppend(t, s, session.EventAssistantAttempt, session.AssistantAttemptData{
		Turn: 1, Step: 1, Stream: chunkStream(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &failure}, nil)),
	}, nil)
	mustAppend(t, s, "llm/retry", map[string]any{
		"retryId": "retry-1", "turn": 1, "step": 1, "provider": "mock", "mode": "normal",
		"policyKey": "test", "retry": 1, "maxRetries": 1, "delayMs": 0,
		"failure": map[string]any{"code": "RATE_LIMIT", "message": "busy"},
	}, nil)
	mustAppend(t, s, "llm/retry-started", RetryStartedData{Turn: 1, Step: 1, Retry: 1}, nil)
	usageChunk(t, s, llm.TokenUsage{InputTokens: 12, OutputTokens: 4, CacheReadTokens: intp(6)}, 1, 1)
	finalUsage(t, s, llm.TokenUsage{
		InputTokens: 14, OutputTokens: 5, CacheReadTokens: intp(8), CacheWriteTokens: intp(1),
	}, 1, 1)
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil)

	eq(t, projectedTokenUsage(t, h, s), TokenUsageProjection{
		UncachedInputTokens: 24, OutputTokens: 7, CacheReadTokens: 11, CacheWriteTokens: 1,
	})
}

func TestTokenUsageAccumulatesDisjointBucketsAcrossSteps(t *testing.T) {
	h := newHarness(t)
	s := h.session
	first := llm.TokenUsage{InputTokens: 10, OutputTokens: 6, ReasoningTokens: intp(5), CacheReadTokens: intp(2)}
	startStep(t, s, 1, 1)
	usageChunk(t, s, first, 1, 1)
	finalUsage(t, s, first, 1, 1)
	second := llm.TokenUsage{InputTokens: 20, OutputTokens: 9, ReasoningTokens: intp(7), CacheWriteTokens: intp(4)}
	startStep(t, s, 1, 2)
	usageChunk(t, s, second, 1, 2)
	finalUsage(t, s, second, 1, 2)

	eq(t, projectedTokenUsage(t, h, s), TokenUsageProjection{
		UncachedInputTokens: 30, OutputTokens: 15, CacheReadTokens: 2, CacheWriteTokens: 4,
	})
}

func TestTokenUsageRetainsAChunkWithoutAFinalMessage(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 9, OutputTokens: 1}, 1, 1)
	mustAppend(t, h.session, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	eq(t, projectedTokenUsage(t, h, h.session), TokenUsageProjection{UncachedInputTokens: 9, OutputTokens: 1})
}

func TestTokenUsageDoesNotEraseHistoricalBillingOnSurfaceReplacement(t *testing.T) {
	h := newHarness(t)
	s := h.session
	value := llm.TokenUsage{InputTokens: 12, OutputTokens: 3}
	startStep(t, s, 1, 1)
	usageChunk(t, s, value, 1, 1)
	finalUsage(t, s, value, 1, 1)
	before := appendUser(t, s, "before compaction")
	appendSummaryMeter(t, h, before, before)
	replaceUser(t, s, before, "compacted")

	eq(t, projectedTokenUsage(t, h, s), TokenUsageProjection{UncachedInputTokens: 12, OutputTokens: 3})
}

func TestTokenUsageRestoresFromAJSONCheckpointAndUnregisters(t *testing.T) {
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	fiber := mustPlugin(t, ctx, Plugin{})
	registry, _ := ctx.Get(sp.Key)
	s, err := store.Create(ctx, "checkpoint", nil)
	if err != nil {
		t.Fatal(err)
	}
	startStep(t, s, 1, 1)
	usageChunk(t, s, llm.TokenUsage{InputTokens: 8, OutputTokens: 2, CacheReadTokens: intp(5)}, 1, 1)
	checkpoint, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	// Round-trip through JSON the way a persisted cache row does.
	roundTripped := roundTripCheckpoint(t, checkpoint)

	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := registry.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snapshot.Values[KeyTokenUsage]; ok {
		t.Fatal("tokenUsage survived the fiber")
	}

	mustPlugin(t, ctx, Plugin{})
	values, err := registry.ViewCheckpoint(roundTripped, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, values[KeyTokenUsage], TokenUsageProjection{UncachedInputTokens: 8, OutputTokens: 2, CacheReadTokens: 5})
}

// recordContext logs one `request/context`.
func recordContext(t *testing.T, s *session.Session, model string, contextWindow *int) {
	t.Helper()
	mustAppend(t, s, session.EventRequestContext, session.RequestContext{Provider: "mock", Model: model, ContextWindow: contextWindow}, nil)
}

// appendAssistant logs one finalized assistant message with usage.
func appendAssistant(t *testing.T, s *session.Session, text string, value llm.TokenUsage, turn, step int) session.SessionSeq {
	t.Helper()
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	event := mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: turn, Step: step, Stream: chunkStream(), Message: message, Usage: &value,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	return event.Seq
}

func TestContextPressureServesNothingForAnEmptyLog(t *testing.T) {
	h := newHarness(t)
	eq(t, h.meter.ContextPressure(h.session), ContextPressureWire{})
}

func TestContextPressureDoesNotSynthesizeZeroBeforeASample(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	recordContext(t, h.session, "small", intp(64000))
	eq(t, h.meter.ContextPressure(h.session), ContextPressureWire{ContextWindow: intp(64000)})
}

func TestContextPressureSumsPromptSideBucketsAndExcludesOutput(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, llm.TokenUsage{
		InputTokens: 100, OutputTokens: 4000, CacheReadTokens: intp(20), CacheWriteTokens: intp(5),
	}, 1, 1)
	eq(t, h.meter.ContextPressure(h.session), ContextPressureWire{PressureTokens: intp(125)})
	eq(t, projectedPressure(t, h, h.session), ContextPressureWire{PressureTokens: intp(125), ProjectedTokens: intp(125)})
}

func TestContextPressureReplacesPressureWithTheNewestRequest(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 10}, 1, 1)
	finalUsage(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 10}, 1, 1)
	startStep(t, h.session, 2, 1)
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 250, OutputTokens: 10}, 2, 1)
	pressure := projectedPressure(t, h, h.session)
	eq(t, *pressure.PressureTokens, 250)
}

func TestContextPressureCarriesTheNewestRecordedCapacity(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	recordContext(t, h.session, "small", intp(64000))
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 10}, 1, 1)
	eq(t, projectedPressure(t, h, h.session), ContextPressureWire{
		PressureTokens: intp(100), ProjectedTokens: intp(100), ContextWindow: intp(64000),
	})
	recordContext(t, h.session, "large", intp(256000))
	eq(t, projectedPressure(t, h, h.session), ContextPressureWire{
		PressureTokens: intp(100), ProjectedTokens: intp(100), ContextWindow: intp(256000),
	})
}

func TestContextPressureRemovesAnOlderCapacityWhenTheNewestRouteHasNone(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	recordContext(t, h.session, "small", intp(64000))
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 10}, 1, 1)
	recordContext(t, h.session, "unknown", nil)
	eq(t, projectedPressure(t, h, h.session), ContextPressureWire{PressureTokens: intp(100), ProjectedTokens: intp(100)})
}

func TestContextPressurePushesNoChangeForUnrelatedEventsOrARestatedCapacity(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	recordContext(t, h.session, "small", intp(64000))
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 10}, 1, 1)
	changed := []string{}
	if _, err := h.reg.OnChanged(h.ctx, func(_ *session.Session, key sp.ProjectionKey, _ any, _ session.SessionSeq) {
		changed = append(changed, key)
	}); err != nil {
		t.Fatal(err)
	}

	mustAppend(t, h.session, "session/end-seed", map[string]any{}, nil)
	eq(t, containsText(changed, KeyContextPressure), false)
	recordContext(t, h.session, "small", intp(64000))
	eq(t, containsText(changed, KeyContextPressure), false)
	recordContext(t, h.session, "large", intp(256000))
	eq(t, containsText(changed, KeyContextPressure), true)
}

func TestContextPressureRestoresFromAJSONCheckpoint(t *testing.T) {
	h := newHarness(t)
	startStep(t, h.session, 1, 1)
	recordContext(t, h.session, "small", intp(64000))
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 42, OutputTokens: 2}, 1, 1)
	checkpoint, err := h.reg.Checkpoint(h.session)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, checkpoint[KeyContextPressure].Ver, 6)
	roundTripped := roundTripCheckpoint(t, checkpoint)
	values, err := h.reg.ViewCheckpoint(roundTripped, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, values[KeyContextPressure], ContextPressureWire{
		PressureTokens: intp(42), ProjectedTokens: intp(42), ContextWindow: intp(64000),
	})
}

func TestContextPressureCarriesTheSampleForwardOverGrowthAndACompaction(t *testing.T) {
	h := newHarness(t)
	s := h.session
	recordContext(t, s, "large", intp(128000))
	question := appendUser(t, s, "a first question worth a few tokens")
	startStep(t, s, 1, 1)
	answer := appendAssistant(t, s, "an answer of some length", llm.TokenUsage{InputTokens: 900, OutputTokens: 20}, 1, 1)
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	afterTurn := projectedPressure(t, h, s)
	eq(t, *afterTurn.PressureTokens, 900)
	if *afterTurn.ProjectedTokens <= 900 {
		t.Fatalf("projected %d did not grow past the sample", *afterTurn.ProjectedTokens)
	}

	grown := appendUser(t, s, "a follow-up question that grows the surface further")
	beforeCompaction := *projectedPressure(t, h, s).ProjectedTokens
	if beforeCompaction <= *afterTurn.ProjectedTokens {
		t.Fatal("surface growth did not grow the projection")
	}

	appendSummaryMeter(t, h, question, grown)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
	mustAppend(t, s, session.EventUserMessage, summary, &session.SurfaceIntent{
		SurfaceOp: session.ReplaceOp(question, grown), SourceEventSeqs: []session.SessionSeq{question, answer, grown},
	})
	compacted := projectedPressure(t, h, s)
	eq(t, *compacted.PressureTokens, 900)
	if *compacted.ProjectedTokens >= beforeCompaction {
		t.Fatalf("compaction did not shrink the projection: %d >= %d", *compacted.ProjectedTokens, beforeCompaction)
	}
}

func TestContextPressureRejectsAShadowClaimWithAMismatchedEndpoint(t *testing.T) {
	for _, endpoint := range []string{"start", "end"} {
		h := newHarness(t)
		first := appendUser(t, h.session, "first")
		last := appendUser(t, h.session, "last")
		appendSummaryMeter(t, h, first, last)
		target := last
		if endpoint == "end" {
			target = first
		}
		summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "test"})
		// The append commits (the session contains observer failures); the
		// contradiction is then reported by every read, never folded away.
		mustAppend(t, h.session, session.EventUserMessage, summary, &session.SurfaceIntent{
			SurfaceOp: session.ReplaceOp(target, target), SourceEventSeqs: []session.SessionSeq{target},
		})
		snapshot, err := h.reg.Snapshot(h.session, nil)
		if err == nil || !strings.Contains(err.Error(), "token surface: replace at seq") ||
			!strings.Contains(err.Error(), "has no adjacent shadow price") {
			t.Fatalf("%s endpoint: snapshot %v %+v", endpoint, err, snapshot)
		}
	}
}

func TestContextPressureFoldsAReplacementWithoutAClaimAtZero(t *testing.T) {
	h := newHarness(t)
	question := appendUser(t, h.session, "a question from an unmetered log")
	startStep(t, h.session, 1, 1)
	usageChunk(t, h.session, llm.TokenUsage{InputTokens: 100, OutputTokens: 1}, 1, 1)
	mustAppend(t, h.session, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	before := projectedPressure(t, h, h.session)
	replaceUser(t, h.session, question, "summary without a preceding claim")
	eq(t, projectedPressure(t, h, h.session), before)
}

func TestContextPressureClampsAProjectionDrivenBelowZero(t *testing.T) {
	h := newHarness(t)
	s := h.session
	recordContext(t, s, "large", intp(128000))
	question := appendUser(t, s, strings.Repeat("a question long enough to outprice the sample", 4))
	startStep(t, s, 1, 1)
	appendAssistant(t, s, "ok", llm.TokenUsage{InputTokens: 3, OutputTokens: 1}, 1, 1)
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	appendSummaryMeter(t, h, question, question)
	replaceUser(t, s, question, ".")
	eq(t, *projectedPressure(t, h, s).ProjectedTokens, 0)
}

// roundTripCheckpoint renders and re-decodes a checkpoint the way a persisted
// cache row does.
func roundTripCheckpoint(t *testing.T, checkpoint sp.ProjectionCheckpoint) sp.ProjectionCheckpoint {
	t.Helper()
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var out sp.ProjectionCheckpoint
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func containsText(list []string, want string) bool {
	for _, entry := range list {
		if entry == want {
			return true
		}
	}
	return false
}
