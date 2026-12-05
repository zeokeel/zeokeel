// Package workspacechanges is the Go port of DSH
// packages/deliverables/workspace-changes (@deepseek-ai/dsh-workspace-changes):
// per-turn workspace change summaries from git working-tree snapshots and
// whole-file captures around file-tool edits, served with their comparisons
// as `ctx.workspaceChanges`.
package workspacechanges

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-workspace-changes"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
