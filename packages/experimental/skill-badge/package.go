// Package skillbadge is the Go port of DSH packages/experimental/skill-badge
// (@deepseek-ai/dsh-skill-badge): the bundled `dsh-badge` skill provider
// registered with `ctx.skills`.
package skillbadge

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-skill-badge"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
