// Package hmr is the Go port of the Host half of DSH packages/client/hmr
// (@deepseek-ai/dsh-client-hmr): the `client-hmr` plugin and its
// `pluginEvents` Remote stream of Web client graph and rebuild changes.
// The browser half (src/client/**) ships as the embedded DSH build.
package hmr

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-hmr"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
