// Port of DSH packages/test-support/tool-testkit/package.json.
//
// Tool definition and execution fixtures for tests and benchmarks. Test
// support only: DSH exports it as `kind: package-library` with no Loader row,
// so the Go port registers nothing and is imported from `_test.go` files.
package tooltestkit

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-testkit"
