// Package lsp is the Go port of DSH packages/lsp/lsp (@deepseek-ai/dsh-lsp):
// the abstract LSP capability seam (`ctx.lsp`) — a language-server provider
// registry keyed by branded id and extension mapping, order-independent
// per-query selection, normalized definition/references/implementation/hover
// requests and results, and the LspError taxonomy.
package lsp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-lsp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
