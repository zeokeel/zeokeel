// Package toolsessionquery is the Go port of DSH
// packages/experimental/tool-session-query
// (@deepseek-ai/dsh-tool-session-query): five model-facing, workspace-authorized
// session-history search and read tools over `ctx.sessionQuery`.
package toolsessionquery

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-session-query"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
