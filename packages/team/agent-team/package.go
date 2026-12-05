// Package agentteam is the Go port of DSH packages/team/agent-team
// (@deepseek-ai/dsh-agent-team): shared task boards owned by subagent tree
// roots, the durable `agentTeam` session projection, and the `agentTeams`
// service (Remote namespace `agentTeams`). Browser code (src/client.ts
// re-exports) is not ported.
package agentteam

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-team"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
