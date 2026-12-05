// Package toolfs is the Go port of DSH packages/fs/tool-fs
// (@deepseek-ai/dsh-tool-fs): the model-facing read, read_image, write,
// edit, and apply_patch tools over `ctx.fs`.
package toolfs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-fs"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
