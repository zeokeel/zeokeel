// Package skillfilesystem is the Go port of DSH
// packages/skill/skill-filesystem (@deepseek-ai/dsh-skill-filesystem): the
// local filesystem skill provider registered on `ctx.skills`.
package skillfilesystem

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-skill-filesystem"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
