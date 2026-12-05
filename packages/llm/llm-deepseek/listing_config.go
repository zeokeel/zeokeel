// Port of DSH packages/llm/llm-deepseek/src/listing-config.ts.
//
// Configuration of a route that follows a `/models` listing: cache timing and
// its validation.

package llmdeepseek

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	schema "github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	// DefaultModelsTimeoutMs is the default deadline of one model-listing request and of a first-use wait.
	DefaultModelsTimeoutMs = 5_000
	// DefaultModelsMaxAgeMs is the default interval between automatic listing refreshes after first use.
	DefaultModelsMaxAgeMs = 600_000
)

// ModelListingConfigFields are the schemas of the listing fields of a route
// Config.
func ModelListingConfigFields() []schema.Prop {
	return []schema.Prop{
		schema.Field("modelsTimeoutMs", schema.Number().Min(jsNumberMinValue).Max(maxTimerDelayMs).Default(float64(DefaultModelsTimeoutMs)).Volatile()),
		schema.Field("modelsMaxAgeMs", schema.Number().Step(1).Min(0).Max(maxSafeInteger).Default(float64(DefaultModelsMaxAgeMs)).Volatile()),
	}
}

// ListingTiming is the listing cache timing of one configuration generation.
type ListingTiming struct {
	// TimeoutMs is the deadline of one listing request.
	TimeoutMs float64
	// MaxAgeMs is the listing age after which the next access refreshes it.
	MaxAgeMs float64
}

// ListingSettings are the listing endpoint and cache timing of one
// configuration generation.
type ListingSettings struct {
	ListingTiming
	// URL is the listing endpoint; it always shares the Messages origin.
	URL string
}

// ResolveListingTiming validates listing timing from plain options
// (`modelsTimeoutMs`, `modelsMaxAgeMs`; absent values take the defaults).
// owner prefixes each failure message.
func ResolveListingTiming(options Options, owner string) (ListingTiming, error) {
	modelsTimeoutMs := numberOr(options, "modelsTimeoutMs", DefaultModelsTimeoutMs)
	modelsMaxAgeMs := numberOr(options, "modelsMaxAgeMs", DefaultModelsMaxAgeMs)
	if !finite(modelsTimeoutMs) || modelsTimeoutMs <= 0 || modelsTimeoutMs > maxTimerDelayMs {
		return ListingTiming{}, fmt.Errorf("%s: modelsTimeoutMs must be a positive finite number no greater than %d", owner, timeout.MaxTimerDelayMs)
	}
	if !isSafeInteger(modelsMaxAgeMs) || modelsMaxAgeMs < 0 {
		return ListingTiming{}, fmt.Errorf("%s: modelsMaxAgeMs must be a non-negative safe integer", owner)
	}
	return ListingTiming{TimeoutMs: modelsTimeoutMs, MaxAgeMs: modelsMaxAgeMs}, nil
}
