// Port of DSH packages/llm/token-meter/src/types.ts.
//
// Public configuration and measurement vocabulary for replay token metering.

package tokenmeter

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// TokenMeterConfig is the token-meter plugin configuration: the fixed
// estimator has no settings, so any supplied key is rejected.
type TokenMeterConfig = map[string]any

// ValidateConfigKeys rejects stale or misspelled keys before defaults can
// hide them. DSH iterates Object.keys(config) and throws on the first key.
func ValidateConfigKeys(config TokenMeterConfig) error {
	for key := range config {
		return &ConfigKeyError{Key: key}
	}
	return nil
}

// ConfigKeyError is DSH's `TokenMeterConfig: unknown key "<key>" (no settings
// are supported)` error.
type ConfigKeyError struct{ Key string }

func (e *ConfigKeyError) Error() string {
	return `TokenMeterConfig: unknown key "` + e.Key + `" (no settings are supported)`
}

// TokenMeasurementBaselineKind is the baseline variant tag (DSH's `kind`).
type TokenMeasurementBaselineKind = string

// Baseline variants.
const (
	// BaselineNone is the empty-log baseline.
	BaselineNone TokenMeasurementBaselineKind = "none"
	// BaselineEstimated is the fixed-heuristic baseline.
	BaselineEstimated TokenMeasurementBaselineKind = "estimated"
	// BaselineUsage is a provider-reported usage baseline.
	BaselineUsage TokenMeasurementBaselineKind = "usage"
)

// TokenMeasurementBaseline is the baseline from which a signed surface delta
// produces current pressure. Usage keeps the recorded provider object
// verbatim (Go has no untyped object; DSH's `Readonly<TokenUsage>`), so
// provider-specific fields survive.
type TokenMeasurementBaseline struct {
	// Kind selects the variant.
	Kind TokenMeasurementBaselineKind
	// Tokens is the baseline pressure (0 for Kind none).
	Tokens int
	// Usage is the provider usage object for Kind usage; nil otherwise.
	Usage json.RawMessage
}

// TokenMeasurement is the detached request-pressure and surface snapshot at
// one consumed log revision.
type TokenMeasurement struct {
	// LogRevision is the number of durable events consumed; equal to the next
	// unread event seq.
	LogRevision session.SessionLogOffset
	// Baseline is the provider or heuristic anchor used for this measurement.
	Baseline TokenMeasurementBaseline
	// SurfaceDeltaTokens is the signed repricing of current surface content
	// relative to the baseline anchor.
	SurfaceDeltaTokens int
	// TotalTokens is the non-negative current request-and-response pressure.
	TotalTokens int
	// SurfaceTokens is the total route-priced request tokens across the
	// current surface (the sum of the node prices).
	SurfaceTokens int
	// Nodes are the current surface nodes in positional head-to-tail order.
	Nodes []TokenSurfaceNode
}

// TokenSurfaceNode is one token-priced node in the current ordered session
// surface.
type TokenSurfaceNode struct {
	// Seq is the durable sequence number of the surface event.
	Seq session.SessionSeq
	// Tokens is the request-pressure price for the exact message projected by
	// this node under the measured route.
	Tokens int
	// HeuristicTokens is the fixed-heuristic price for the same message,
	// independent of any route.
	HeuristicTokens int
}
