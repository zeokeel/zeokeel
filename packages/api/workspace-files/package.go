// Package workspacefiles is the Go port of DSH packages/api/workspace-files
// (@deepseek-ai/dsh-api-workspace-files): the Host `workspaceFiles` Remote
// namespace — bounded text and byte reads, stats, workspace directory
// listings, ripgrep-backed workspace search, and the filesystem change feed.
package workspacefiles

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-workspace-files"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
