// Package toolgoal is the Go port of DSH packages/goal/tool-goal
// (@deepseek-ai/dsh-tool-goal): the model-facing `get_goal`, `create_goal`,
// and `update_goal` tools over the persisted same-session goal domain.
package toolgoal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-goal"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
