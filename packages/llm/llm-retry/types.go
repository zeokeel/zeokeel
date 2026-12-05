// Port of DSH packages/llm/llm-retry/src/types.ts.

package llmretry

import "github.com/zeokeel/zeokeel/packages/llm/llm"

// Session event types this package records.
const (
	// EventRetry is the durable, non-surface record of one provider-routed
	// retry scheduled after a failed request attempt.
	EventRetry = "llm/retry"
	// EventRetryStarted is the durable transition written after a retry
	// wait succeeds and before the next request attempt starts.
	EventRetryStarted = "llm/retry-started"
)

// LlmRetryEventData is the durable payload recorded before one
// provider-routed model-request retry wait. Mode is `normal` (MaxRetries
// present) or `always` (MaxRetries nil). JSON member order matches DSH.
type LlmRetryEventData struct {
	RetryID    RetryId        `json:"retryId"`
	Turn       int            `json:"turn"`
	Step       int            `json:"step"`
	Provider   string         `json:"provider"`
	Mode       string         `json:"mode"`
	PolicyKey  string         `json:"policyKey"`
	Retry      int            `json:"retry"`
	MaxRetries *int           `json:"maxRetries,omitempty"`
	DelayMs    float64        `json:"delayMs"`
	Failure    llm.LlmFailure `json:"failure"`
}

// LlmRetryStartedEventData is the durable transition recorded after one
// retry delay completes.
type LlmRetryStartedEventData struct {
	RetryID RetryId `json:"retryId"`
	Turn    int     `json:"turn"`
	Step    int     `json:"step"`
	Retry   int     `json:"retry"`
}
