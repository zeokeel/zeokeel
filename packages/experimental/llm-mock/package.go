// Package llmmock is the Go port of DSH packages/experimental/llm-mock
// (@deepseek-ai/dsh-llm-mock): a keyless mock model route that answers every
// call with fixed text.
package llmmock

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-mock"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
