// Package tencentdocs is the Go port of DSH packages/connector/tencent-docs
// (@deepseek-ai/dsh-tencent-docs): the Tencent Docs plugin — Tencent Docs's hosted MCP server,
// authorized through the shared MCP manager.
package tencentdocs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tencent-docs"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
