// Package planmode is the Go port of DSH packages/plan/plan-mode
// (@deepseek-ai/dsh-plan-mode): logged per-agent plan collaboration state
// (`ctx.planMode`), the `plan:policy`/`plan:status` prompt sections, the
// `/plan` command, and the progressively disclosed `exit_plan_mode` tool.
package planmode

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-plan-mode"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
