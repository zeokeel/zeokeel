// Package time is the Go port of DSH packages/util/time
// (@deepseek-ai/dsh-util-time): strict instant and IANA zone parsing,
// millisecond spans, and bounded Cron/RRULE recurrence arithmetic.
//
// The library validates, canonicalizes, parses, and renders one canonical
// instant format; it produces no model-facing text and owns no failure
// vocabulary. A refusal that carries a reason is a discriminated result, and
// each caller maps that reason onto its own domain code and diagnostic.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row. Importers usually alias it (for example
// `dshtime "github.com/zeokeel/zeokeel/packages/util/time"`) because its name
// matches the standard library's.
//
// Epoch values are int64 milliseconds (DSH: JS numbers). Deviations from DSH
// are listed in PARITY.md.
package time

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-util-time"
