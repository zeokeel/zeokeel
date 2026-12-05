// Package storagedomain is the Go port of DSH
// packages/storage/storage-domain (@deepseek-ai/dsh-storage-domain): the
// domain data form (`ctx.storage.domain`, also `ctx.storageDomain`) —
// schema-validated, change-emitting KV domains over storage backends.
// Consumers depend on this package and never touch backends directly.
package storagedomain

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-storage-domain"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
