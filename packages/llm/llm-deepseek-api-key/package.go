// Package llmdeepseekapikey is the Go port of DSH
// packages/llm/llm-deepseek-api-key (@deepseek-ai/dsh-llm-deepseek-api-key):
// API-key authentication, credential-gated discovery, and the official model
// listing for the official DeepSeek route `deepseek-official`.
package llmdeepseekapikey

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-deepseek-api-key"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
