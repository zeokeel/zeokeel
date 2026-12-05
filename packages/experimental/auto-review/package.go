// Package autoreview is the Go port of DSH packages/experimental/auto-review
// (@deepseek-ai/dsh-experimental-auto-review): the LLM-backed per-call
// authorization gate behind the current-session-only Auto permission preset.
package autoreview

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-auto-review"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
