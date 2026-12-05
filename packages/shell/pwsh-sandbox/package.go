// Package pwshsandbox is the Go port of DSH packages/shell/pwsh-sandbox
// (@deepseek-ai/dsh-pwsh-sandbox): the sandbox-consuming PowerShell executor,
// the pwsh twin of dsh-bash-sandbox. It wraps the exact local pwsh argv
// through `ctx.sandbox` (on Windows the ACL restricted-token runner chain),
// inherits local process mechanics, and reports the selected mode,
// enforcement, and denial facts.
package pwshsandbox

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-pwsh-sandbox"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
