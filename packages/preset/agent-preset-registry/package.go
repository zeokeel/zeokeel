// Package agentpresetregistry is the Go port of DSH
// packages/preset/agent-preset-registry (@deepseek-ai/dsh-agent-preset-registry):
// the registry of YAML-declared Agent presets (`ctx.agentPresets`), the
// isolated plugin trees ("revisions") live Agents retain, and the
// `agentPresets/*` Remote methods.
package agentpresetregistry

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-preset-registry"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
