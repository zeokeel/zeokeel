// Package computerusecuadrivermcp is the Go port of DSH
// packages/experimental/computer-use-cua-driver-mcp
// (@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp): exclusive
// computer use through an installed Cua Driver MCP executable.
//
// The MCP client owns discovery, execution, image admission and reconnection;
// this package owns the executable configuration and the single computer-use
// reservation.
package computerusecuadrivermcp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
