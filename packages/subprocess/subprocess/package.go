// Package subprocess is the Go port of DSH packages/subprocess/subprocess
// (@deepseek-ai/dsh-subprocess): the `ctx.subprocess` Service Definition —
// execution-world executable lookup, fully specified provider-managed
// process ranges with raw or collected stdio, and one terminal-process
// primitive. The local implementation lives in
// packages/subprocess/subprocess-local.
//
// The package is a seam (DSH exports an abstract Service class), so it
// registers no Loader row.
package subprocess

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subprocess"

// ControlEntry is the `./control` subpath export (a library entry, not a
// Loader row).
const ControlEntry = PackageName + "/control"
