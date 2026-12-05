// Package workspace is the Go port of DSH packages/workspace/workspace
// (@deepseek-ai/dsh-workspace): the workspace entity registry
// (`ctx.workspaceRegistry`) — durable workspace records, stable registry
// order, and header-validated session membership over the domain data form.
package workspace

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-workspace"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
