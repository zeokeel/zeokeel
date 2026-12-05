// Package frontendstatic is the Go port of DSH packages/host/frontend-static
// (@deepseek-ai/dsh-host-frontend-static): the SPA dist server that claims the
// webserver fallback seat and serves the built Web shell from an fs.FS.
package frontendstatic

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-frontend-static"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
