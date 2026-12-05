// Package bashsandbox is the Go port of DSH packages/shell/bash-sandbox
// (@deepseek-ai/dsh-bash-sandbox): the sandbox-consuming bash executor. It
// wraps the exact local bash argv through `ctx.sandbox`, inherits the local
// process mechanics of dsh-bash-local, and reports the selected mode,
// enforcement, and denial facts.
package bashsandbox

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-bash-sandbox"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
