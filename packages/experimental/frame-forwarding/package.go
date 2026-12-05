// Package frameforwarding is the Go port of the Host half of DSH
// packages/experimental/frame-forwarding (@deepseek-ai/dsh-frame-forwarding):
// the `frameForwarding` service and Remote namespace that open
// frame-forwarding channels over Desktop's shared textures. The browser half
// ships from the published npm artifact.
package frameforwarding

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-frame-forwarding"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
