// Port of DSH packages/test-support/llm-mock-server/package.json.
//
// Scriptable Messages-compatible fault server for testing LLM adapters and
// recovery policy without a provider key. Test support only: DSH exposes no
// installable binary and registers no Loader row, so the Go port registers
// nothing and is imported from `_test.go` files (or driven through Main).
package llmmockserver

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-mock-server"
