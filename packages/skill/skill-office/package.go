// Package skilloffice is the Go port of DSH packages/skill/skill-office
// (@deepseek-ai/dsh-skill-office): the bundled `office` skill (Word,
// PowerPoint, and Excel workflows and Office operation guidance) registered
// with `ctx.skills`.
package skilloffice

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-skill-office"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
