// Package deepseekllmapiextensions is the Go port of DSH
// packages/llm/deepseek-llm-api-extensions
// (@deepseek-ai/dsh-deepseek-llm-api-extensions): the
// `deepseekLlmApiExtensions` registry through which plugins contribute
// top-level request-body fields and `x-deepseek-harness-` headers to official
// DeepSeek requests.
package deepseekllmapiextensions

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-deepseek-llm-api-extensions"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
