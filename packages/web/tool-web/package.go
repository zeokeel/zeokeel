// Package toolweb is the Go port of DSH packages/web/tool-web
// (@deepseek-ai/dsh-tool-web): the model-facing `web_search` and `web_fetch`
// tools over the `ctx.web` capability seam. This package owns schemas,
// validation, prompt guidance, limits, and presentation, never concrete
// providers.
package toolweb

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-web"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
