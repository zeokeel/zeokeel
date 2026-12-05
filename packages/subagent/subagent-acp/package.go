// Package subagentacp is the Go port of DSH
// packages/subagent/subagent-acp (@deepseek-ai/dsh-subagent-acp): an
// out-of-process ACP subagent backend that drives one child agent in a spawned
// subprocess over the Agent Client Protocol (newline-delimited JSON-RPC 2.0).
//
// Each child has its own process, session, model, and tools, so it shares no
// Cordis context and advertises no parent-enforced start capabilities.
package subagentacp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-acp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
