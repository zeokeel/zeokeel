// Package toolpwshpersistent is the Go port of DSH
// packages/shell/tool-pwsh-persistent (@deepseek-ai/dsh-tool-pwsh-persistent):
// the model-facing persistent `pwsh` tool over the owner-scoped PTY seam
// (`ctx.terminals`).
package toolpwshpersistent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-pwsh-persistent"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
