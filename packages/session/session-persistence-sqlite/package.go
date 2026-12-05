// Package sessionpersistencesqlite is the Go port of DSH
// packages/session/session-persistence-sqlite
// (@deepseek-ai/dsh-session-persistence-sqlite): Session event rows in one
// SQLite database keyed by Session id, projected through SessionPersistence
// handles. The schema, SQL text (resources/sql, embedded verbatim), pragmas,
// row encodings, routing records and migrations match DSH, so DSH and
// ZeoKeel open the same `<root>/.segments/sessions.sqlite`.
package sessionpersistencesqlite

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-persistence-sqlite"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
