// Package webfetchhttp is the Go port of DSH packages/web/web-fetch-http
// (@deepseek-ai/dsh-web-fetch-http): the anonymous HTTP(S) fetch provider
// (`http`) registered into the `ctx.web` seam.
package webfetchhttp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-web-fetch-http"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
