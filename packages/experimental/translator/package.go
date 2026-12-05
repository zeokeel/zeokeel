// Package translator is the Go port of DSH packages/experimental/translator
// (@deepseek-ai/dsh-experimental-translator): the experimental `translator`
// Host service. It translates one bounded text fragment through an anonymous
// Bing (default) or Google endpoint, or through an explicitly selected native
// DeepSeek Flash route, and retains results in an existing Session so later
// identical requests reuse them without another provider query.
package translator

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-translator"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
