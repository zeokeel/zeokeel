// Package toolpwsh is the Go port of DSH packages/shell/tool-pwsh
// (@deepseek-ai/dsh-tool-pwsh): the model-facing non-persistent PowerShell
// tool over the `ctx.shell` capability seam.
package toolpwsh

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-pwsh"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
