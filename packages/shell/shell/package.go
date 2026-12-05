// Package shell is the Go port of DSH packages/shell/shell
// (@deepseek-ai/dsh-shell): the abstract bash executor seam (`ctx.shell`) —
// foreground commands and background process handles — plus the shared
// exit-status marker parse. Job ids, ownership, polling, and notices belong
// to dsh-jobs.
//
// The package is a seam (DSH exports an abstract Service class), so it
// registers no Loader row.
package shell

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-shell"
