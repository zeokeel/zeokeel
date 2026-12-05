// Package attachment is the Go port of DSH packages/attachment/attachment
// (@deepseek-ai/dsh-attachment): the durable immutable attachment storage
// seam (`ctx.attachments`). DSH exports no Cordis plugin from this package
// (only the abstract AttachmentStore service), so no Loader row is
// registered.
package attachment

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-attachment"
