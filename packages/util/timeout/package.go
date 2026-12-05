// Package timeout is the Go port of DSH packages/util/timeout
// (@deepseek-ai/dsh-timeout): shared timeout arithmetic, cancellation fusion,
// and classification. DSH notifies through AbortSignal; the Go port notifies
// through context.Context, with the TimeoutReason carried as the context's
// cancellation cause. It is a plain library and registers no Loader row.
package timeout

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-timeout"
