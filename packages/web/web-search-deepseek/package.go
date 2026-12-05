// Package websearchdeepseek is the Go port of DSH packages/web/web-search-deepseek
// (@deepseek-ai/dsh-web-search-deepseek): the DeepSeek-backed search provider
// (`deepseek-official`, native `web_search` through the Anthropic-compatible
// Messages API) registered into the `ctx.web` seam.
package websearchdeepseek

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-web-search-deepseek"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
