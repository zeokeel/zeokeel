// Package ralphbundle is the Go port of DSH packages/experimental/ralph-bundle
// (@deepseek-ai/dsh-experimental-ralph-bundle): an optional, unlisted bundle
// whose substance is its Rows patch (DSH `src/index.ts` is `export {}`). It
// registers no Loader row.
package ralphbundle

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-ralph-bundle"

// ListedByDefault is the package.json `dsh.bundle.listedByDefault` flag.
const ListedByDefault = false
