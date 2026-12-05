// Package hmr is the Go port of DSH packages/boot/hmr (@deepseek-ai/dsh-hmr):
// the `hmr` service that serializes module replacement, Include refreshes and
// profile-configuration reloads through one queue (`runExclusive`).
//
// Go deviation (PORTING.md §7, PARITY.md): plugins are compiled in and the
// embedded artifacts never change, so no module or configuration watcher is
// installed and no `hmr/*` event is emitted. The queue, Config, readiness
// contract and `watchConfig` registration bookkeeping are DSH's.
package hmr

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-hmr"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
