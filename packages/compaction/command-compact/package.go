// Package commandcompact is the Go port of DSH
// packages/compaction/command-compact (@deepseek-ai/dsh-command-compact):
// the human-facing `/compact` command over the backend-independent
// compaction seam.
package commandcompact

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-command-compact"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
