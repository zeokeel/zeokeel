// Package officialbundles is the Go port of DSH packages/util/official-bundles
// (@deepseek-ai/dsh-official-bundles): the installation-owned lists of official
// dsh bundles (shipped profile templates, optional, on-demand, connector, and
// retired bundles), the plugin manager's protected and presented packages, and
// the offline catalogs of on-demand and connector bundles.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row. Sets are exported as map[string]bool; treat every
// exported value as read-only.
package officialbundles

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-official-bundles"
