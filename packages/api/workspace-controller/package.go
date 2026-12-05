// Package workspacecontroller is the Go port of the Host half of DSH
// packages/api/workspace-controller (@deepseek-ai/dsh-api-workspace-controller):
// the `workspace` Remote namespace (explicit Workspace commands and the
// reconnect-safe `follow` projection) and the `directoryPicker` Remote
// namespace over the `ctx.directoryPicker` seam. Browser code under
// src/client/** is not ported.
package workspacecontroller

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-workspace-controller"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
