// Package sessionturnoutline is the Go port of DSH
// packages/session/session-turn-outline (@deepseek-ai/dsh-session-turn-outline):
// the `turnOutline` projection unit — every started turn with its
// `turn/start` seq and bounded prompt/response previews.
package sessionturnoutline

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-turn-outline"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
