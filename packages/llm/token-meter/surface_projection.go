// Port of DSH packages/llm/token-meter/src/surface-projection.ts.
//
// The context-pressure projection's O(1) surface-token fold. Its checkpoint
// keeps scalar totals rather than the retained surface used by measurement.
// Replacements ride the compact seam's shadow-price protocol: the metering
// event immediately before a surface `replace` (`compaction/summary` or
// `compaction/prune`) states the heuristic price of the exact replaced range,
// so the fold keeps a running total plus at most one pending claim and never
// retains per-node prices.

package tokenmeter

import (
	"fmt"
	"math"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// ShadowPriceContradiction is the producer-contract violation DSH throws: a
// surface replacement arrived with an armed claim for a different range (or a
// system message where a metered range was priced). It must fail loud rather
// than let the running total drift.
type ShadowPriceContradiction struct{ Message string }

// Error implements error.
func (e *ShadowPriceContradiction) Error() string { return e.Message }

// ShadowPriceClaim is one armed shadow price: the heuristic tokens of the
// surface range the IMMEDIATELY following event replaces. Plain JSON — it is
// part of the persisted unit state while armed.
type ShadowPriceClaim struct {
	// Start is the declared inclusive first surface-node seq of the priced range.
	Start session.SessionSeq `json:"start"`
	// End is the declared inclusive last surface-node seq of the priced range.
	End session.SessionSeq `json:"end"`
	// Tokens is the heuristic tokens of the priced range under the fixed estimator.
	Tokens int `json:"tokens"`
}

// SurfaceTokensFold is one event's effect on a running surface-token total.
type SurfaceTokensFold struct {
	// DeltaTokens is the signed change in the surface total; 0 for events off
	// the surface.
	DeltaTokens int
	// Claim is the claim to carry into the next event; nil when none survives.
	Claim *ShadowPriceClaim
}

// shadowPriceData is the shared `{shadowedRange, shadowedTokenCount}` pair of
// the compaction shadow-price events (the full payloads differ).
type shadowPriceData struct {
	ShadowedRange      compaction.ShadowedRange `json:"shadowedRange"`
	ShadowedTokenCount float64                  `json:"shadowedTokenCount"`
}

// shadowPriceOf reads the shadow price of a `compaction/summary` or
// `compaction/prune` event.
func shadowPriceOf(event session.SessionEvent) (ShadowPriceClaim, error) {
	data, err := session.DecodeData[shadowPriceData](event)
	if err != nil {
		return ShadowPriceClaim{}, err
	}
	return ShadowPriceClaim{
		Start:  data.ShadowedRange.Start,
		End:    data.ShadowedRange.End,
		Tokens: int(math.Round(data.ShadowedTokenCount)),
	}, nil
}

// FoldSurfaceProjection folds one committed event onto a running
// surface-token total. A shadow-price event arms a claim; any other event
// expires it, and a surface `replace` consumes the claim naming its exact
// range. A replace with no claim folds with zero delta because the bounded
// state cannot reconstruct the replaced range; an armed claim for another
// range fails because the adjacent events contradict each other.
func FoldSurfaceProjection(claim *ShadowPriceClaim, event session.SessionEvent) (SurfaceTokensFold, error) {
	if event.Type == compaction.EventSummary || event.Type == compaction.EventPrune {
		next, err := shadowPriceOf(event)
		if err != nil {
			return SurfaceTokensFold{}, err
		}
		return SurfaceTokensFold{DeltaTokens: 0, Claim: &next}, nil
	}
	if !session.IsSurfaceEvent(event) {
		return SurfaceTokensFold{DeltaTokens: 0}, nil
	}
	tokens := 0
	if message := session.DeriveEventMessage(event, nil); message != nil {
		tokens = EstimateMessage(*message)
	}
	op := event.SurfaceOp
	if op == nil || !op.Replace {
		return SurfaceTokensFold{DeltaTokens: tokens}, nil
	}
	// Sessions recorded before the shadow-price protocol log replacements with
	// no adjacent metering event; the bounded state cannot reconstruct the
	// replaced range's price, so fold those neutrally.
	if claim == nil {
		return SurfaceTokensFold{DeltaTokens: 0}, nil
	}
	if claim.Start != op.StartSeq || claim.End != op.EndSeq {
		return SurfaceTokensFold{}, &ShadowPriceContradiction{Message: fmt.Sprintf(
			"token surface: replace at seq %d over range %d-%d has no adjacent shadow price (armed claim covers %d-%d)",
			event.Seq, op.StartSeq, op.EndSeq, claim.Start, claim.End,
		)}
	}
	return SurfaceTokensFold{DeltaTokens: tokens - claim.Tokens}, nil
}
