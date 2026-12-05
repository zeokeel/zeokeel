// Package agentloop is the Go port of DSH packages/core/agent-loop
// (@deepseek-ai/dsh-agent-loop): the concrete agent factory (`agentLoop`
// service) and the ReactLoopAgent driver over queued turns and step-boundary
// input. Every model request is derived from the Session log.
package agentloop

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-loop"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
