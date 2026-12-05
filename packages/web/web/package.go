// Package web is the Go port of DSH packages/web/web (@deepseek-ai/dsh-web):
// the abstract web access capability seam (`ctx.web`) — the search/fetch
// provider registry, registration-order-independent selection, the
// request/result vocabulary, and the WebError taxonomy.
package web

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-web"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
