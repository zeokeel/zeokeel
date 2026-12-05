// Port of DSH packages/llm/token-meter/src/projection.ts.
//
// Pure client-safe token-projection vocabulary. DSH merges the three keys into
// `SessionProjectionMap`; Go carries them as plain JSON structs registered
// under the same string keys.

package tokenmeter

// Projection keys contributed by this package.
const (
	// KeyTokenUsage is the cumulative provider-usage projection key.
	KeyTokenUsage = "tokenUsage"
	// KeyContextPressure is the request-pressure projection key
	// (summary-excluded).
	KeyContextPressure = "contextPressure"
	// KeyContextBreakdown is the composition projection key
	// (summary-excluded).
	KeyContextBreakdown = "contextBreakdown"
	// KeyTokenMeasurement is the host-only measurement facts key.
	KeyTokenMeasurement = "tokenMeasurement"
)

// TokenUsageProjection is durable cumulative provider usage for a complete
// session log. The four buckets are disjoint: reasoning tokens are already
// included in OutputTokens and are not accumulated again.
type TokenUsageProjection struct {
	UncachedInputTokens int `json:"uncachedInputTokens"`
	OutputTokens        int `json:"outputTokens"`
	CacheReadTokens     int `json:"cacheReadTokens"`
	CacheWriteTokens    int `json:"cacheWriteTokens"`
}

// ContextPressureProjection is approximate context occupancy for a status
// display. The fields are deliberately NOT one atomic request observation:
// each is a last-wins record of a different moment.
type ContextPressureProjection struct {
	// PressureTokens is the provider-reported prompt size of the most recent
	// request: uncached input plus cache reads and writes (nil = absent).
	PressureTokens *int `json:"pressureTokens,omitempty"`
	// ProjectedTokens is what the NEXT request's prompt would cost:
	// PressureTokens plus the heuristic repricing of everything the surface
	// gained or lost since that sample (nil = absent).
	ProjectedTokens *int `json:"projectedTokens,omitempty"`
	// ContextWindow is the newest recorded route capacity (nil = absent).
	ContextWindow *int `json:"contextWindow,omitempty"`
}

// ContextBreakdownProjection is the heuristic composition of the next
// request's context: what the prompt is made of, not what it costs.
type ContextBreakdownProjection struct {
	// SystemTokens is the heuristic tokens of all nonempty surviving system
	// messages; 0 when none exists.
	SystemTokens int `json:"systemTokens"`
	// ToolsTokens is the heuristic tokens of the newest request envelope's
	// tool schemas; 0 before any request.
	ToolsTokens int `json:"toolsTokens"`
	// MessageTokens is the heuristic tokens of every other visible surface
	// node.
	MessageTokens int `json:"messageTokens"`
}
