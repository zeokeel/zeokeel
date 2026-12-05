// Package mcpresources is the Go port of DSH packages/mcp/mcp-resources
// (@deepseek-ai/dsh-mcp-resources): scoped MCP resource providers and the
// shared model-facing resource tools.
package mcpresources

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-mcp-resources"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
