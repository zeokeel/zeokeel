// Package toolagentteam is the Go port of DSH packages/team/tool-agent-team
// (@deepseek-ai/dsh-tool-agent-team): the scoped model-facing Agent Teams
// tools (`team_task_create|list|get|update`) and the `team:policy` prompt
// section over `ctx.agentTeams`.
package toolagentteam

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-agent-team"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
