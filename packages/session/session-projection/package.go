// Package sessionprojection is the Go port of DSH
// packages/session/session-projection (@deepseek-ai/dsh-session-projection):
// the `sessionProjections` registry that drives every registered projection
// unit (a pure synchronous fold over committed Session events) eagerly,
// serves consistent snapshot cuts, publishes the change feed, and produces /
// restores persisted checkpoint rows.
package sessionprojection

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-projection"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
