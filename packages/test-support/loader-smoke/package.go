// Port of DSH packages/test-support/loader-smoke/package.json.
//
// Shared subprocess and direct-agent harness for keyless example smoke tests.
// Test support only: DSH exports it as `kind: package-library` with no Loader
// row, so the Go port registers nothing.
package loadersmoke

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-loader-smoke"
