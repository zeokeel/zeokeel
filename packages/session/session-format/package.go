// Package sessionformat is the Go port of DSH packages/session/session-format
// (@deepseek-ai/dsh-session-format): pure adjacent streaming Session format
// migration machinery — lossless JSON value checks, header-only migration,
// physical codec dispatch, and canonical `session[.vN].jsonl` naming.
//
// It is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row. Go-only additions (the ordered JSON value model and
// typed v4 event payloads) are listed in PARITY.md.
package sessionformat

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-format"
