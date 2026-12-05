// Package outputretention is the Go port of DSH packages/util/output-retention
// (@deepseek-ai/dsh-output-retention): bounded model-facing output for tools
// that must cap how much context they return.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row.
package outputretention

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-output-retention"
