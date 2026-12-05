// Package notion is the Go port of DSH packages/connector/notion
// (@deepseek-ai/dsh-notion): the Notion plugin — Notion's hosted MCP server,
// authorized through the shared MCP manager.
package notion

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-notion"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
