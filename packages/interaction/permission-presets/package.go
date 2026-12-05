// Package permissionpresets is the Go port of DSH
// packages/interaction/permission-presets (@deepseek-ai/dsh-permission-presets):
// user-facing permission presets (`ctx.permissionPresets`) — one
// product-level Permissions select bundling the sandbox-mode and
// approval-policy knobs, written through to their own session events.
package permissionpresets

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-permission-presets"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
