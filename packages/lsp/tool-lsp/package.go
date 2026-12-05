// Package toollsp is the Go port of DSH packages/lsp/tool-lsp
// (@deepseek-ai/dsh-tool-lsp): the model-facing `lsp` tool over `ctx.lsp`.
package toollsp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-lsp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
