// Package llm is the Go port of DSH packages/llm/llm (@deepseek-ai/dsh-llm):
// the provider-neutral `llm` service (adapter/provider registry, model
// catalog, configurable-provider directory, model discovery, the
// `llm/stream` waterfall), the request/stream/message vocabulary, usage, the
// chunk assembler, and the compact assistant-stream records.
package llm

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
