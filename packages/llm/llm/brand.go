// Port of DSH packages/llm/llm/src/brand.ts.
//
// dsh-llm's owned branded ids: tool-call correlation and provider request
// diagnostics. Go spells each brand as a distinct string type; conversion is
// the brand constructor (no validation, as in DSH).

package llm

// MessageID is the stable identity carried by one message across inbox, log,
// and model-request boundaries (DSH `MessageId`).
type MessageID string

// ToolCallID correlates a model-issued tool call with its result.
// Provider-issued for real adapters; synthesized by mocks/assembler fallbacks.
type ToolCallID string

// ProviderRequestID is a provider-issued request identifier retained for
// diagnostics across package boundaries.
type ProviderRequestID string

// LlmAttemptID is the identity of one model streaming attempt, unique within
// one Agent lifecycle.
type LlmAttemptID string

// ReasoningEffortID is an adapter-owned identifier for one model's
// selectable reasoning effort.
type ReasoningEffortID string
