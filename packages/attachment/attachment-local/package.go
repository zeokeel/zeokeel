// Package attachmentlocal is the Go port of DSH
// packages/attachment/attachment-local (@deepseek-ai/dsh-attachment-local):
// private content-addressed attachment storage below the harness home
// (`<home>/attachments/v1`, request-image cache under
// `<home>/cache/attachments`), with the same layout, object names and
// publication protocol as DSH so both products share one home.
package attachmentlocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-attachment-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
