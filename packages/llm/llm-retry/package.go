// Package llmretry is the Go port of DSH packages/llm/llm-retry
// (@deepseek-ai/dsh-llm-retry): provider-routed model-request retry policy
// on the agent loop's `agent/request-error` recovery extension point. Each
// scheduled retry is durable (`llm/retry`) before its cancellable wait.
package llmretry

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-retry"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
