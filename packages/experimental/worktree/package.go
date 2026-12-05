// Package worktree is the Go port of DSH packages/experimental/worktree
// (@deepseek-ai/dsh-experimental-worktree): it creates a named Git worktree
// and changes the calling Session's working directory, moves a Session into
// and out of an existing checkout of the pool, restores a removed checkout,
// and reclaims a clean, unreferenced checkout when the Session that created
// it is archived.
package worktree

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-worktree"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
