// Package lspstdio is the Go port of DSH packages/lsp/lsp-stdio
// (@deepseek-ai/dsh-lsp-stdio): the generic stdio language-server provider
// for the LSP capability seam (`ctx.lsp`). It spawns configured servers
// through `ctx.subprocess`, translates JSON-RPC, and serves transient-open
// goToDefinition/findReferences/goToImplementation/hover queries in the host
// filesystem namespace (`ctx.fs`).
package lspstdio

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-lsp-stdio"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
