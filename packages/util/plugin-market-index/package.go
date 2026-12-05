// Package pluginmarketindex is the Go port of DSH
// packages/util/plugin-market-index (@deepseek-ai/dsh-plugin-market-index):
// plugin market index format 1 — JSON validation, relative icon resolution,
// and pinned install arguments — plus the Git index address syntax of the
// `./source` subpath.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row.
package pluginmarketindex

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-plugin-market-index"
