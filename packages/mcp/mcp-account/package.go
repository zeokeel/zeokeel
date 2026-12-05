// Package mcpaccount is the Go port of DSH packages/mcp/mcp-account
// (@deepseek-ai/dsh-mcp-account): MCP connector accounts on the Plugins page.
// A connector plugin registers its OAuth server with `mcpAccounts`, which
// shows the server's account through `connectorAccounts`, authorized through
// the MCP manager.
package mcpaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-mcp-account"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
