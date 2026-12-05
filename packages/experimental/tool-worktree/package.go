// Package toolworktree is the Go port of DSH
// packages/experimental/tool-worktree (@deepseek-ai/dsh-experimental-tool-worktree):
// model tools for entering a Git worktree, which is created when no worktree
// has the requested name, and for returning to the source checkout, through
// the shared runtime.
package toolworktree

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-tool-worktree"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
