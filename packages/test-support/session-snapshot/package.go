// Port of DSH packages/test-support/session-snapshot/package.json.
//
// Session-log snapshot support for keyless profile tests: manifests, identity
// redaction, normalization, workspace checks, and the fixture naming rules.
// Test support only: DSH exports it as `kind: package-library` with no Loader
// row, so the Go port registers nothing.
package sessionsnapshot

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-snapshot"
