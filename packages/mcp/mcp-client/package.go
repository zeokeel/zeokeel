// Package mcpclient is the Go port of DSH packages/mcp/mcp-client
// (@deepseek-ai/dsh-mcp-client): connects to MCP servers over stdio or
// Streamable HTTP and registers their tools on `ctx.tools` under
// server-qualified public names (`mcp__<serverName>__<rawName>`).
//
// One plugin instance connects to one MCP server. A plugin that manages
// servers (mcp-manager) creates its own McpClientHost to validate, mount,
// probe, and authorize them.
package mcpclient

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-mcp-client"

// PluginName is the Cordis plugin name used by loader diagnostics.
const PluginName = "mcp-client"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
