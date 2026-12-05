// Package toolbashpersistent is the Go port of DSH
// packages/shell/tool-bash-persistent (@deepseek-ai/dsh-tool-bash-persistent):
// the model-facing persistent `bash` tool over the owner-scoped PTY seam
// (`ctx.terminals`).
package toolbashpersistent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-bash-persistent"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
