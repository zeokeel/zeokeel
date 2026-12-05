// Package mcpmanager is the Go port of DSH packages/mcp/mcp-manager
// (@deepseek-ai/dsh-mcp-manager): the MCP server manager (`ctx.mcpManager`),
// one fleet of mcp-client instances built from configured and registered
// entries.
package mcpmanager

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-mcp-manager"

// ServerRowPackageName is the subpath entry `@deepseek-ai/dsh-mcp-manager/server`.
const ServerRowPackageName = "@deepseek-ai/dsh-mcp-manager/server"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
	registry.Register(ServerRowPackageName, func() cordis.Plugin { return ServerRowPlugin{} })
}
