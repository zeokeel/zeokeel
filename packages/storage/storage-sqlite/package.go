// Package storagesqlite is the Go port of DSH packages/storage/storage-sqlite
// (@deepseek-ai/dsh-storage-sqlite): the SQLite KV backend `sqlite` of the
// storage hub. One database file hosts every routed unit, document-per-row;
// the schema, pragmas, table names and value encoding match DSH so both
// programs open the same database file.
package storagesqlite

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-storage-sqlite"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
