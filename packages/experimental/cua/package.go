// Package cua is the Go port of DSH packages/experimental/cua
// (@deepseek-ai/dsh-cua): shared Computer Use application objects,
// authorization, and logged tool execution (host half). Platform providers
// (cua-macos, cua-windows) call InstallCua with their CuaBackend.
package cua

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-cua"

// Plugin is the host marker for the optional Client contribution (DSH
// `export function apply(): void {}`); platform providers install native
// execution separately.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin; the marker owns nothing.
func (Plugin) Activate(cordis.Context, cordis.Value) error { return nil }

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
