// Port of DSH packages/llm/llm-retry/src/brand.ts.

package llmretry

// RetryId is the stable identity shared by every attempt in one
// request-step retry chain (an opaque implementation-minted string).
type RetryId string
