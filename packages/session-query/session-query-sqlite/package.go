// Package sessionquerysqlite is the Go port of DSH
// packages/session-query/session-query-sqlite
// (@deepseek-ai/dsh-session-query-sqlite): the concrete `ctx.sessionQuery`
// backend with SQLite FTS5 search over the live-preferred corpus.
package sessionquerysqlite

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-query-sqlite"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
