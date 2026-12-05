// Package values is the Go port of DSH packages/util/values
// (@deepseek-ai/dsh-util-values): JSON-value and immutable-value helpers, plus
// PartialArguments, the lazily scanned view over streaming tool-call argument
// JSON.
//
// It is a plain library (no Cordis plugin), so it registers no Loader row.
// JS-realm/prototype specifics are adapted to Go's JSON value shapes; see
// PARITY.md.
package values

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-util-values"
