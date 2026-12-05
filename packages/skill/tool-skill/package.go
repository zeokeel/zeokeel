// Package toolskill is the Go port of DSH packages/skill/tool-skill
// (@deepseek-ai/dsh-tool-skill): the durable session skill catalog and the
// model-facing `skill` loader tool.
package toolskill

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-skill"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
