// Package agent is the Go port of DSH packages/core/agent
// (@deepseek-ai/dsh-agent): the Agent interface, the `agents` registry
// (live agents, factory delegation, process-local initiator scope), the
// `agent` typert lookup and scoped Context, the agent event vocabulary with
// its fused scope-carrier dispatch, the model-selection and turn-boundary
// Session projections, consumed-work accounting, and the `turn` archive
// admission family. Concrete creation and driving belong to the loop.
package agent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent"

func init() {
	if err := gateway.DeclareLookup(AgentLookup); err != nil {
		panic(err)
	}
	if err := gateway.DeclareContext(AgentContext); err != nil {
		panic(err)
	}
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
