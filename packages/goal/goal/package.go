// Package goal is the Go port of DSH packages/goal/goal (@deepseek-ai/dsh-goal):
// event-sourced same-session goal state, compare-and-set mutations, and
// process-local continuation activation (`ctx.goals`, Remote namespace
// `goals`). Browser code (src/client.ts re-exports) is not ported.
package goal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-goal"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
