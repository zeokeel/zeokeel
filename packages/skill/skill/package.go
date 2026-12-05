// Package skill is the Go port of DSH packages/skill/skill
// (@deepseek-ai/dsh-skill): the agent skill provider registry, the Service
// Definition role of the skill capability seam (`ctx.skills`). Concrete
// providers decide where skills come from; this service merges provider
// catalogs, resolves the winning skill for a name, and exposes the winning
// summaries and definitions to consumers.
package skill

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-skill"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
