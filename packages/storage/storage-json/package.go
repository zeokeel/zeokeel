// Package storagejson is the Go port of DSH packages/storage/storage-json
// (@deepseek-ai/dsh-storage-json): the JSON file KV backend `json` of the
// storage hub. Every file it writes is byte-identical to what DSH writes for
// the same state, so DSH and ZeoKeel share one storages root.
package storagejson

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-storage-json"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
