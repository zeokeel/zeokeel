// Package sharedtexture is the Go port of the Host half of DSH
// packages/shared-texture/shared-texture (@deepseek-ai/dsh-shared-texture):
// the abstract Host `ctx.sharedTexture` capability seam and its no-op Loader
// entry. The Loader mounts this package to deliver its Client half (served
// from the published npm artifact); a presentation host provides the Host
// service by implementing SharedTexture.
package sharedtexture

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-shared-texture"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
