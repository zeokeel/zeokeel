// Port of DSH packages/test-support/remote-mock/package.json.
//
// Endpoint-named mock for Typert Remote traffic: a table of unary answers and
// stream scripts, live stream control, a log, and the Connection carrier face.
// Test support only: DSH exports it as `kind: package-library` with no Loader
// row, so the Go port registers nothing.
package remotemock

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-remote-mock"
