// Package loader is the Go port of DSH packages/typert/loader
// (@deepseek-ai/dsh-typert-loader): automatic `ctx.typert` registration of
// the Typert contributions of mounted Loader entries.
package loader

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-typert-loader"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
