// Package dsherror is the Go port of DSH packages/util/error
// (@deepseek-ai/dsh-error): the harness error base carrying a stable
// machine-routable code and a chained cause.
//
// The Go package name is dsherror rather than the directory-derived "error",
// which would shadow the predeclared error type in every importing file (see
// PARITY.md). It is a plain library and registers no Loader row.
package dsherror

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-error"
