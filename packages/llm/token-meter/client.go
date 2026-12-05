// Port of DSH packages/llm/token-meter/src/client.ts.
//
// The DSH file is the browser-safe subpath export
// (`@deepseek-ai/dsh-token-meter/client`): it re-exports the projection
// vocabulary from projection.ts and DeriveTurnTokenUsage with its types from
// turn-usage.ts. Go has no subpath export, so the same declarations live in
// projection.go and turn_usage.go; this file records the mapping and keeps the
// one-to-one file correspondence.

package tokenmeter
