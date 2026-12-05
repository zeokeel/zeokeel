// Port of DSH packages/llm/llm-deepseek/src/file-id.ts.
//
// DeepSeek Files API identifiers.

package llmdeepseek

// DeepSeekFileID is the opaque identifier returned by the DeepSeek Files API.
type DeepSeekFileID string

// DeepSeekFileScope is the non-secret digest identifying one endpoint and
// API-key file namespace.
type DeepSeekFileScope string
