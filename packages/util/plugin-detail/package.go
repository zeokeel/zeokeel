// Package plugindetail is the Go port of DSH packages/util/plugin-detail
// (@deepseek-ai/dsh-plugin-detail): plugin detail documents without state —
// language chains, the `meta.detail` or README selection of a package, image
// destinations beside a document, and read-only file sources for local
// packages and published npm versions.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row.
package plugindetail

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-plugin-detail"
