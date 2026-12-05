// Package compactionbasic is the Go port of DSH
// packages/compaction/compaction-basic (@deepseek-ai/dsh-compaction-basic):
// the dependency-light replay-aware compaction backend (`ctx.compaction`).
package compactionbasic

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-compaction-basic"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
