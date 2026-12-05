// Package sandboxpolicygit is the Go port of DSH
// packages/experimental/sandbox-policy-git (@deepseek-ai/dsh-sandbox-policy-git):
// it grants each Session that works in a linked Git worktree write access to
// the Git directory the worktree shares with its repository, through
// `sandboxPolicy.RegisterWritableRoot`.
package sandboxpolicygit

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sandbox-policy-git"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
