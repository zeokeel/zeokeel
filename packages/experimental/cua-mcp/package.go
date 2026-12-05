// Package cuamcp is the Go port of DSH packages/experimental/cua-mcp
// (@deepseek-ai/dsh-cua-mcp): Computer Use as an MCP stdio server. The
// package is an optional profile bundle whose `cordis.patch.yml` composes the
// standalone `cua-mcp` profile; its Loader row is the profile's frontend,
// which serves `cua_get_api_reference`, the connection Agent's
// `cua_run_code`, and `cua_reset` to an external MCP client.
package cuamcp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports; it is also
// the frontend row's Loader name.
const PackageName = "@deepseek-ai/dsh-cua-mcp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
