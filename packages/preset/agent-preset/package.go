// Package agentpreset is the Go port of DSH packages/preset/agent-preset
// (@deepseek-ai/dsh-agent-preset): a declarative preset row in an ordinary
// Cordis composition, submitted to the `agentPresets` registry.
package agentpreset

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-preset"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
