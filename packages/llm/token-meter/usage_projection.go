// Port of DSH packages/llm/token-meter/src/usage-projection.ts.
//
// Pure folds for durable provider-reported token usage and context occupancy.
// Both units are registered by the token-meter plugin; the first is
// client-visible and summary-included, the second is summary-excluded.

package tokenmeter

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// zeroBuckets is the empty cumulative usage.
func zeroBuckets() TokenUsageProjection { return TokenUsageProjection{} }

// bucketsFrom splits provider usage into the four disjoint projection buckets.
func bucketsFrom(usage llm.TokenUsage) TokenUsageProjection {
	projection := TokenUsageProjection{
		UncachedInputTokens: usage.InputTokens,
		OutputTokens:        usage.OutputTokens,
	}
	if usage.CacheReadTokens != nil {
		projection.CacheReadTokens = *usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		projection.CacheWriteTokens = *usage.CacheWriteTokens
	}
	return projection
}

func bucketsEqual(left, right TokenUsageProjection) bool { return left == right }

// addReplacing subtracts one replaced sample and adds the new one.
func addReplacing(totals TokenUsageProjection, previous *TokenUsageProjection, next TokenUsageProjection) TokenUsageProjection {
	out := TokenUsageProjection{
		UncachedInputTokens: totals.UncachedInputTokens + next.UncachedInputTokens,
		OutputTokens:        totals.OutputTokens + next.OutputTokens,
		CacheReadTokens:     totals.CacheReadTokens + next.CacheReadTokens,
		CacheWriteTokens:    totals.CacheWriteTokens + next.CacheWriteTokens,
	}
	if previous != nil {
		out.UncachedInputTokens -= previous.UncachedInputTokens
		out.OutputTokens -= previous.OutputTokens
		out.CacheReadTokens -= previous.CacheReadTokens
		out.CacheWriteTokens -= previous.CacheWriteTokens
	}
	return out
}

// tokenUsageLast is the last sample's attempt coordinates.
type tokenUsageLast struct {
	Turn    int                  `json:"turn"`
	Step    int                  `json:"step"`
	Buckets TokenUsageProjection `json:"buckets"`
}

// TokenUsageState is the tokenUsage unit's state (checkpoint shape).
type TokenUsageState struct {
	Totals TokenUsageProjection `json:"totals"`
	Last   *tokenUsageLast      `json:"last"`
}

// validateProjectionValue accepts one projection row (strict, non-negative
// integers).
func validateProjectionValue(raw json.RawMessage, label string) (TokenUsageProjection, error) {
	fields, err := strictObject(raw, "uncachedInputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens")
	if err != nil {
		return TokenUsageProjection{}, fmt.Errorf("%s: %w", label, err)
	}
	out := TokenUsageProjection{}
	targets := []struct {
		key   string
		value *int
	}{
		{"uncachedInputTokens", &out.UncachedInputTokens},
		{"outputTokens", &out.OutputTokens},
		{"cacheReadTokens", &out.CacheReadTokens},
		{"cacheWriteTokens", &out.CacheWriteTokens},
	}
	for _, target := range targets {
		number, err := nonNegativeInteger(fields[target.key], label+"."+target.key)
		if err != nil {
			return TokenUsageProjection{}, err
		}
		*target.value = number
	}
	return out, nil
}

// nonNegativeInteger decodes `z.number().int().nonnegative()`.
func nonNegativeInteger(raw json.RawMessage, label string) (int, error) {
	if raw == nil {
		return 0, fmt.Errorf("%s is required", label)
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil ||
		number < 0 || number != float64(int64(number)) {
		return 0, fmt.Errorf("%s must be a non-negative integer", label)
	}
	return int(number), nil
}

// tokenUsageStateSchema validates a persisted tokenUsage row.
func tokenUsageStateSchema(raw json.RawMessage) (*TokenUsageState, error) {
	fields, err := strictObject(raw, "totals", "last")
	if err != nil {
		return nil, err
	}
	totals, err := validateProjectionValue(fields["totals"], "totals")
	if err != nil {
		return nil, err
	}
	state := &TokenUsageState{Totals: totals}
	last := fields["last"]
	if last == nil {
		return nil, errors.New("last is required")
	}
	if !isJSONNull(last) {
		lastFields, err := strictObject(last, "turn", "step", "buckets")
		if err != nil {
			return nil, fmt.Errorf("last: %w", err)
		}
		value := &tokenUsageLast{}
		if value.Turn, err = nonNegativeInteger(lastFields["turn"], "last.turn"); err != nil {
			return nil, err
		}
		if value.Step, err = nonNegativeInteger(lastFields["step"], "last.step"); err != nil {
			return nil, err
		}
		if value.Buckets, err = validateProjectionValue(lastFields["buckets"], "last.buckets"); err != nil {
			return nil, err
		}
		state.Last = value
	}
	return state, nil
}

// UsageOf returns the usage one durable Assistant settlement reports for its
// attempt, if any.
func UsageOf(event session.SessionEvent) (llm.TokenUsage, bool) {
	if event.Type != session.EventAssistantMessage && event.Type != session.EventAssistantAttempt {
		return llm.TokenUsage{}, false
	}
	if event.Type == session.EventAssistantMessage {
		if raw := rawMember(event, "usage"); raw != nil {
			var usage llm.TokenUsage
			if err := json.Unmarshal(raw, &usage); err == nil {
				return usage, true
			}
			return llm.TokenUsage{}, false
		}
	}
	stream, err := eventStream(event)
	if err != nil {
		return llm.TokenUsage{}, false
	}
	chunk, ok := llm.LastAssistantStreamChunk(stream, llm.ChunkUsage)
	if !ok || chunk.Usage == nil {
		return llm.TokenUsage{}, false
	}
	return *chunk.Usage, true
}

// TokenUsageProjectionDefinition is the cumulative provider-usage unit. Each
// v2 Assistant settlement contributes the last usage sample embedded in its
// stream; `llm/retry-started` closes the replacement slot so the retried
// attempt adds to the total.
var TokenUsageProjectionDefinition = sp.ProjectionDefinition[*TokenUsageState]{
	Key:          KeyTokenUsage,
	StateVersion: 2,
	StateSchema:  tokenUsageStateSchema,
	Init: func(session.SessionHeader, session.SessionLogOffset) *TokenUsageState {
		return &TokenUsageState{Totals: zeroBuckets()}
	},
	Apply: func(state *TokenUsageState, event session.SessionEvent) *TokenUsageState {
		if state == nil {
			state = &TokenUsageState{Totals: zeroBuckets()}
		}
		if event.Type == "llm/retry-started" {
			data, err := session.DecodeData[RetryStartedData](event)
			if err != nil {
				return state
			}
			if state.Last != nil && state.Last.Turn == data.Turn && state.Last.Step == data.Step {
				next := *state
				next.Last = nil
				return &next
			}
			return state
		}
		if event.Type != session.EventAssistantMessage && event.Type != session.EventAssistantAttempt {
			return state
		}
		sample, ok := UsageOf(event)
		if !ok {
			return state
		}
		data, err := session.DecodeData[attemptCoordinates](event)
		if err != nil {
			return state
		}
		buckets := bucketsFrom(sample)
		var previous *TokenUsageProjection
		if state.Last != nil && state.Last.Turn == data.Turn && state.Last.Step == data.Step {
			previous = &state.Last.Buckets
		}
		if previous != nil && bucketsEqual(*previous, buckets) {
			return state
		}
		next := *state
		next.Totals = addReplacing(state.Totals, previous, buckets)
		next.Last = &tokenUsageLast{Turn: data.Turn, Step: data.Step, Buckets: buckets}
		return &next
	},
	Wire: &sp.Wire[*TokenUsageState]{
		ViewSchema: validateProjectionView,
		View:       func(state *TokenUsageState) any { return state.Totals },
	},
}

// attemptCoordinates is the `{turn, step}` subset shared by
// `assistant/message` and `assistant/attempt`.
type attemptCoordinates struct {
	Turn int `json:"turn"`
	Step int `json:"step"`
}

// RetryStartedData is the `llm/retry-started` payload subset this package
// reads (the retry owner declares the full payload).
type RetryStartedData struct {
	Turn  int `json:"turn"`
	Step  int `json:"step"`
	Retry int `json:"retry"`
}

// validateProjectionView validates the wire view (DSH `viewSchema.parse`).
func validateProjectionView(value any) error {
	projection, ok := value.(TokenUsageProjection)
	if !ok {
		return errors.New("tokenUsage view must be a TokenUsageProjection")
	}
	if projection.UncachedInputTokens < 0 || projection.OutputTokens < 0 ||
		projection.CacheReadTokens < 0 || projection.CacheWriteTokens < 0 {
		return errors.New("tokenUsage view buckets must be non-negative")
	}
	return nil
}

// pressureFrom is prompt-side pressure of one request: input plus cache
// traffic, no output.
func pressureFrom(usage llm.TokenUsage) int {
	total := usage.InputTokens
	if usage.CacheReadTokens != nil {
		total += *usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		total += *usage.CacheWriteTokens
	}
	return total
}

// ContextPressureState is the host fold state for provider pressure and
// surface adjustments.
type ContextPressureState struct {
	ContextWindow        *int              `json:"contextWindow,omitempty"`
	PressureTokens       *int              `json:"pressureTokens,omitempty"`
	SurfaceTokens        int               `json:"surfaceTokens"`
	SampledSurfaceTokens *int              `json:"sampledSurfaceTokens,omitempty"`
	Claim                *ShadowPriceClaim `json:"claim,omitempty"`
}

// contextPressureStateSchema validates a persisted contextPressure row.
func contextPressureStateSchema(raw json.RawMessage) (*ContextPressureState, error) {
	fields, err := strictObject(raw, "contextWindow", "pressureTokens", "surfaceTokens", "sampledSurfaceTokens", "claim")
	if err != nil {
		return nil, err
	}
	state := &ContextPressureState{}
	if window, ok := fields["contextWindow"]; ok {
		value, err := positiveInteger(window, "contextWindow")
		if err != nil {
			return nil, err
		}
		state.ContextWindow = &value
	}
	if pressure, ok := fields["pressureTokens"]; ok {
		value, err := nonNegativeInteger(pressure, "pressureTokens")
		if err != nil {
			return nil, err
		}
		state.PressureTokens = &value
	}
	if state.SurfaceTokens, err = nonNegativeInteger(fields["surfaceTokens"], "surfaceTokens"); err != nil {
		return nil, err
	}
	if sampled, ok := fields["sampledSurfaceTokens"]; ok {
		value, err := nonNegativeInteger(sampled, "sampledSurfaceTokens")
		if err != nil {
			return nil, err
		}
		state.SampledSurfaceTokens = &value
	}
	if claim, ok := fields["claim"]; ok && claim != nil {
		value, err := decodeShadowPriceClaim(claim)
		if err != nil {
			return nil, fmt.Errorf("claim: %w", err)
		}
		state.Claim = &value
	}
	return state, nil
}

// positiveInteger decodes `z.number().int().positive()`.
func positiveInteger(raw json.RawMessage, label string) (int, error) {
	value, err := nonNegativeInteger(raw, label)
	if err != nil {
		return 0, err
	}
	if value == 0 {
		return 0, fmt.Errorf("%s must be a positive integer", label)
	}
	return value, nil
}

// decodeShadowPriceClaim validates the persisted claim shape.
func decodeShadowPriceClaim(raw json.RawMessage) (ShadowPriceClaim, error) {
	fields, err := strictObject(raw, "start", "end", "tokens")
	if err != nil {
		return ShadowPriceClaim{}, err
	}
	var claim ShadowPriceClaim
	start, err := nonNegativeInteger(fields["start"], "start")
	if err != nil {
		return ShadowPriceClaim{}, err
	}
	end, err := nonNegativeInteger(fields["end"], "end")
	if err != nil {
		return ShadowPriceClaim{}, err
	}
	tokens, err := nonNegativeInteger(fields["tokens"], "tokens")
	if err != nil {
		return ShadowPriceClaim{}, err
	}
	claim.Start, claim.End, claim.Tokens = session.SessionSeq(start), session.SessionSeq(end), tokens
	return claim, nil
}

// ContextPressureWire is the client view of the context-pressure unit.
type ContextPressureWire struct {
	ContextWindow   *int `json:"contextWindow,omitempty"`
	PressureTokens  *int `json:"pressureTokens,omitempty"`
	ProjectedTokens *int `json:"projectedTokens,omitempty"`
}

// ContextPressureProjectionDefinition is the context-occupancy unit.
//
// Independent last-wins slots: the newest usage sample supplies the provider
// numerator, the newest `request/context` record the denominator. The state
// also carries a running surface total alongside the sample and publishes
// `projectedTokens` — the sample plus the surface's signed movement since it
// was taken — so occupancy answers for the next request rather than the last
// one.
var ContextPressureProjectionDefinition = sp.ProjectionDefinition[*ContextPressureState]{
	Key:          KeyContextPressure,
	StateVersion: 6,
	StateSchema:  contextPressureStateSchema,
	Init: func(session.SessionHeader, session.SessionLogOffset) *ContextPressureState {
		return &ContextPressureState{}
	},
	Apply: func(state *ContextPressureState, event session.SessionEvent) *ContextPressureState {
		if state == nil {
			state = &ContextPressureState{}
		}
		fold, err := FoldSurfaceProjection(state.Claim, event)
		if err != nil {
			var contradiction *ShadowPriceContradiction
			if errors.As(err, &contradiction) {
				// DSH throws out of the projection drive: the session contains
				// and logs the throw, the drive aborts for this event, and a
				// later snapshot() read reports the same error through the
				// registry's fold error channel.
				panic(contradiction)
			}
			return state
		}
		next := state
		mutate := func() *ContextPressureState {
			if next == state {
				copied := *state
				next = &copied
			}
			return next
		}
		if event.Type == session.EventRequestContext {
			if window, err := session.DecodeData[session.RequestContext](event); err == nil &&
				!intPtrEqual(window.ContextWindow, next.ContextWindow) {
				target := mutate()
				if window.ContextWindow != nil {
					value := *window.ContextWindow
					target.ContextWindow = &value
				} else {
					target.ContextWindow = nil
				}
			}
		}
		if usage, ok := UsageOf(event); ok {
			pressure := pressureFrom(usage)
			if next.PressureTokens == nil || *next.PressureTokens != pressure ||
				next.SampledSurfaceTokens == nil || *next.SampledSurfaceTokens != next.SurfaceTokens {
				target := mutate()
				value := pressure
				sampled := target.SurfaceTokens
				target.PressureTokens = &value
				target.SampledSurfaceTokens = &sampled
			}
		}
		if fold.DeltaTokens != 0 {
			mutate().SurfaceTokens += fold.DeltaTokens
		}
		// A defined fold.claim is always freshly built, so presence decides
		// claim bookkeeping: no claim before or after this event leaves the
		// state as is.
		if state.Claim != nil || fold.Claim != nil {
			mutate().Claim = fold.Claim
		}
		return next
	},
	Wire: &sp.Wire[*ContextPressureState]{
		ViewSchema: validateContextPressureView,
		View: func(state *ContextPressureState) any {
			view := ContextPressureWire{ContextWindow: state.ContextWindow, PressureTokens: state.PressureTokens}
			if state.PressureTokens != nil && state.SampledSurfaceTokens != nil {
				projected := *state.PressureTokens + state.SurfaceTokens - *state.SampledSurfaceTokens
				if projected < 0 {
					projected = 0
				}
				view.ProjectedTokens = &projected
			}
			return view
		},
		NoSummary: true,
	},
}

func validateContextPressureView(value any) error {
	view, ok := value.(ContextPressureWire)
	if !ok {
		return errors.New("contextPressure view must be a ContextPressureWire")
	}
	if view.PressureTokens != nil && *view.PressureTokens < 0 {
		return errors.New("contextPressure.pressureTokens must be non-negative")
	}
	if view.ProjectedTokens != nil && *view.ProjectedTokens < 0 {
		return errors.New("contextPressure.projectedTokens must be non-negative")
	}
	if view.ContextWindow != nil && *view.ContextWindow <= 0 {
		return errors.New("contextPressure.contextWindow must be positive")
	}
	return nil
}

func intPtrEqual(left, right *int) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
