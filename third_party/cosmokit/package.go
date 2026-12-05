// Package cosmokit is the Go port of DSH vendor/cosmokit
// (@deepseek-ai/cosmokit): the helpers Host code needs with JavaScript
// semantics worth keeping — deep clone and deep equality over JSON-shaped
// values, immutable volatile config references, binary codecs, time parsing
// and formatting, string case conversion and array set helpers. Helpers that
// are a Go one-liner (noop, defineProperty, type-level utilities, `is`) are not
// ported; see PARITY.md.
package cosmokit

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cosmokit"
