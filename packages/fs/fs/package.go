// Package fs is the Go port of DSH packages/fs/fs (@deepseek-ai/dsh-fs): the
// abstract filesystem capability seam (`ctx.fs`) — the vocabulary types, the
// FileSystem service contract (text IO plus optional version-guarded atomic
// mutations), the typed error taxonomy, and the fs/* policy event names.
//
// The package is a seam (DSH exports an abstract Service class), so it
// registers no Loader row.
package fs

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-fs"
