// Package compaction is the Go port of DSH packages/compaction/compaction
// (@deepseek-ai/dsh-compaction): the abstract compaction service seam
// (`ctx.compaction`), the `compaction/*` Session event vocabulary, the
// checkpoint message source, and the tool-pairing balance helpers. It is a
// Service Definition package: it registers no Loader row; backends provide
// `ctx.compaction`.
package compaction

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-compaction"
