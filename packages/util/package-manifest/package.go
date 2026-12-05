// Package packagemanifest is the Go port of DSH packages/util/package-manifest
// (@deepseek-ai/dsh-package-manifest): the shared declarations for package.json
// fields (identity, engines, the `dsh` author block) and plugin display
// metadata. Each reader owns JSON validation and resolved defaults.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row.
package packagemanifest

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-package-manifest"
