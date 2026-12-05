// Package compactiontoolresultpruner is the Go port of DSH
// packages/compaction/compaction-tool-result-pruner
// (@deepseek-ai/dsh-compaction-tool-result-pruner): the deterministic,
// replay-safe tool-result pruning service (`ctx.toolResultPruner`).
package compactiontoolresultpruner

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-compaction-tool-result-pruner"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
