// Package toolbash is the Go port of DSH packages/shell/tool-bash
// (@deepseek-ai/dsh-tool-bash): the model-facing non-persistent `bash` tool
// over the `ctx.shell` capability seam.
package toolbash

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-bash"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
