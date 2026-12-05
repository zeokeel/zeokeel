// Package credentials is the Go port of DSH packages/credentials/credentials
// (@deepseek-ai/dsh-credentials): the abstract credential seam
// (`ctx.credentials`). Settings carry references to secrets; providers own the
// values and their storage.
//
// DSH exports no Cordis plugin from this package (only the abstract Service),
// so no registry row is registered.
package credentials

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-credentials"
