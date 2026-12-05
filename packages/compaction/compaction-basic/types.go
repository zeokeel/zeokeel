// Port of DSH packages/compaction/compaction-basic/src/types.ts.

package compactionbasic

import "github.com/zeokeel/zeokeel/packages/llm/llm"

// LlmRequestPurposeCompaction is the `compaction` LlmRequestPurposeMap entry
// this package claims (stamped on every summarization request).
const LlmRequestPurposeCompaction = "compaction"

// CompactionPolicyConfig is the policy fields shared by the default policy and
// exact model overrides; nil fields are unset (DSH `undefined`).
type CompactionPolicyConfig struct {
	// ThresholdRatio is the window fraction for pressure (default 0.8).
	ThresholdRatio *float64
	// HeadroomTokens is additional pressure headroom beyond the routed output
	// reservation (default 65536).
	HeadroomTokens *int
	// RetainRatio is the recent-context fraction (mutually exclusive with
	// RetainTokens).
	RetainRatio *float64
	// RetainTokens is the absolute recent-context budget.
	RetainTokens *int
	// SummarizationProvider is the summary provider ("" = inherit).
	SummarizationProvider *string
	// SummarizationModel is the summary model ("" = inherit).
	SummarizationModel *string
	// MaxTokens is the provider generation cap for summarization.
	MaxTokens *int
	// CompactionRetries is the extra attempt count (default 1).
	CompactionRetries *int
	// MaxOverflowRetries is the overflow-recovery retry cap (default 1).
	MaxOverflowRetries *int
}

// ModelCompactPolicyConfig is one exact provider/model override.
type ModelCompactPolicyConfig struct {
	Provider string
	Model    string
	CompactionPolicyConfig
}

// BasicCompactionConfig is the plugin configuration.
type BasicCompactionConfig struct {
	CompactionPolicyConfig
	// ModelPolicies are exact provider/model overrides.
	ModelPolicies []ModelCompactPolicyConfig
	// Auto enables the automatic listeners (default true).
	Auto *bool
}

// ResolvedRetention is exactly one validated retention form.
type ResolvedRetention struct {
	// RetainRatio is the fraction form (nil when RetainTokens is set).
	RetainRatio *float64
	// RetainTokens is the absolute form (nil when RetainRatio is set).
	RetainTokens *int
}

// ResolvedPolicyFields are the validated policy fields shared before and after
// exact-target matching.
type ResolvedPolicyFields struct {
	ThresholdRatio        float64
	HeadroomTokens        int
	SummarizationProvider string
	SummarizationModel    string
	MaxTokens             int
	CompactionRetries     int
	MaxOverflowRetries    int
}

// ResolvedConfig is the validated config whose target-specific defaults remain
// unresolved.
type ResolvedConfig struct {
	ResolvedPolicyFields
	ResolvedRetention
	ModelPolicies []ModelCompactPolicyConfig
	Auto          bool
}

// LlmCallTarget is the routed provider/model pair.
type LlmCallTarget struct {
	Provider string
	Model    string
}

// ResolvedTargetPolicy is the fully merged policy for one routed target,
// before capacity scaling.
type ResolvedTargetPolicy struct {
	ResolvedPolicyFields
	ResolvedRetention
	Target LlmCallTarget
}

// ResolvedCompactSpec is one routed model's concrete budgets.
type ResolvedCompactSpec struct {
	Target                LlmCallTarget
	ContextWindow         int
	ThresholdRatio        float64
	ThresholdTokens       int
	RetainTokens          int
	SummarizationProvider string
	SummarizationModel    string
	MaxTokens             int
	CompactionRetries     int
	MaxOverflowRetries    int
}

// SummaryRoute is the exact provider/model pair of one summarization request.
type SummaryRoute = LlmCallTarget

var _ = llm.LlmCallConfig{}
