// Package storage is the Go port of DSH packages/storage/storage
// (@deepseek-ai/dsh-storage): the storage hub (`ctx.storage`) — a named
// backend registry plus mounted data-form facilities. The hub performs no IO;
// backends own media, data forms own semantics.
package storage

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-storage"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
