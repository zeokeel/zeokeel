// Package sessiontitle is the Go port of DSH packages/session/session-title
// (@deepseek-ai/dsh-session-title): the log-backed `sessionTitle` service,
// the deterministic first-prompt fallback, the `title` / `titleInput`
// projection units, and the single optional title-provider registration.
package sessiontitle

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-title"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
