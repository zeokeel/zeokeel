// Package toolterminal is the Go port of DSH packages/experimental/tool-terminal
// (@deepseek-ai/dsh-tool-terminal): six model-facing persistent PTY tools over
// the owner-scoped terminal registry (`ctx.terminals`), with generic
// background-job integration through `ctx.jobs`. It owns no Remote method.
package toolterminal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-terminal"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
