// Package cuamacos ports DSH @deepseek-ai/dsh-cua-macos
// (packages/experimental/cua-macos): the macOS native provider for the shared
// Computer Use application and window API.
//
// The real helper is DSH's signed Swift application; the Go host resolves,
// starts and speaks to it over the same private protocol. Ordinary Linux has
// no macOS computer-use backend, so the row stays unmounted there exactly as
// DSH's patch disables it.

package cuamacos

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH npm package name.
const PackageName = "@deepseek-ai/dsh-cua-macos"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
