// Package sessionstats is the Go port of DSH packages/session/session-stats
// (@deepseek-ai/dsh-session-stats): the `sessionStats` projection unit —
// whole-log turn/step counts and LLM/tool/first-token/decode wall times
// served through the session-projection seam.
package sessionstats

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-stats"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
