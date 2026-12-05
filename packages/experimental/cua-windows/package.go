// Package cuawindows ports DSH @deepseek-ai/dsh-cua-windows
// (packages/experimental/cua-windows): the Windows C# computer-use provider
// over the shared application and window API.
//
// The helper itself is DSH's signed C# desktop service; the Go host resolves,
// starts and speaks to it over the same private protocol. Ordinary Linux is
// unsupported exactly as DSH refuses it (only native Windows or WSL work).

package cuawindows

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH npm package name.
const PackageName = "@deepseek-ai/dsh-cua-windows"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
