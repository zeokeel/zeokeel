// Package homepaths is the Go port of DSH packages/util/home-paths
// (@deepseek-ai/dsh-home-paths): shared filesystem path helpers for the
// harness home and the shared agent configuration root.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row. The one product deviation — the home root is
// $ZEOKEEL_HOME, falling back to ~/.zeokeel — is recorded in PARITY.md.
package homepaths

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-home-paths"
