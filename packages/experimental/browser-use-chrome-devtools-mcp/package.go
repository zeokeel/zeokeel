// Package browserusechromedevtoolsmcp is the Go port of DSH
// packages/experimental/browser-use-chrome-devtools-mcp
// (@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp): per-Session
// Chromium tools through a `chrome-devtools-mcp` server.
package browserusechromedevtoolsmcp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
