// Package pwshlocal is the Go port of DSH packages/shell/pwsh-local
// (@deepseek-ai/dsh-pwsh-local): the local PowerShell implementation of the
// `ctx.shell` seam. DSH mirrors dsh-bash-local call-for-call by design; the
// Go port reuses bash-local's execution engine under the `pwsh-local`
// diagnostic prefix instead of duplicating it.
package pwshlocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-pwsh-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
