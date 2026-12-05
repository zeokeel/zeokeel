// Package sandbox is the Go port of DSH packages/sandbox/sandbox
// (@deepseek-ai/dsh-sandbox): the abstract same-world process-confinement
// seam (`ctx.sandbox`) — the confinement vocabulary, the SandboxProvider
// contract, the writable-root derivation shared by every allow-list dialect,
// the runner-failure / denial diagnostics, and the escalation choreography.
//
// The package is a seam (DSH exports an abstract Service class), so it
// registers no Loader row; the local provider lives in
// packages/sandbox/sandbox-local.
package sandbox

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sandbox"
