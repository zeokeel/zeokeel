// Package sessionprojectioncache is the Go port of DSH
// packages/session/session-projection-cache
// (@deepseek-ai/dsh-session-projection-cache): the persisted projection
// cache (`ctx.sessionProjectionCache`), one checkpoint record per session on
// the `session_projcache` storage domain.
package sessionprojectioncache

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-projection-cache"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
