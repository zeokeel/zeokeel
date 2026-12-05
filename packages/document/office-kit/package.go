// Package officekit is the Go port of DSH packages/document/office-kit
// (@deepseek-ai/dsh-office-kit): the shared Host Office provider
// (`ctx.officeKit`) with bounded admission and caching, Poppler PDF
// rasterization through short-lived subprocesses, the private output store,
// and the `officeKit/render` / `officeKit/generation` Remote methods.
package officekit

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-office-kit"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
