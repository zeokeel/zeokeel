// Package webdeepseekapi is the Go port of DSH packages/web/web-deepseek-api
// (@deepseek-ai/dsh-web-deepseek-api): the DeepSeek Search API and Fetch API
// providers (`deepseek-search-api`, `deepseek-fetch-api`) registered into the
// `ctx.web` seam.
package webdeepseekapi

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-web-deepseek-api"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
