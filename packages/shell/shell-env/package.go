// Package shellenv is the Go port of DSH packages/shell/shell-env
// (@deepseek-ai/dsh-shell-env): the tool-independent `ctx.shellEnv` registry
// of trusted, per-execution `DSH_*` variables consumed by the model-facing
// shell tools.
package shellenv

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-shell-env"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
