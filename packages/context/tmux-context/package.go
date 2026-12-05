// Package tmuxcontext is the Go port of DSH packages/context/tmux-context
// (@deepseek-ai/dsh-tmux-context): opt-in request-preparation tmux-location
// context. The first step of a turn appends durable, source-attributed
// context naming the tmux session, window, and pane this agent process runs
// in, plus the window's pane-tree layout, when that state changed since the
// last injection.
package tmuxcontext

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tmux-context"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
