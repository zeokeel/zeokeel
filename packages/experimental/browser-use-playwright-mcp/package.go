// Package browseruseplaywrightmcp is the Go port of DSH
// packages/experimental/browser-use-playwright-mcp
// (@deepseek-ai/dsh-experimental-browser-use-playwright-mcp): per-Session
// Chromium tools from a Playwright MCP server.
package browseruseplaywrightmcp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-browser-use-playwright-mcp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
