// Package linear is the Go port of DSH packages/connector/linear
// (@deepseek-ai/dsh-linear): the Linear plugin — Linear's hosted MCP server,
// authorized through the shared MCP manager.
package linear

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-linear"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
