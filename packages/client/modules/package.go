// Package modules is the Go port of the host half of DSH
// packages/client/modules (@deepseek-ai/dsh-client-modules): it scans the
// Loader for packages declaring `dsh.client`, composes `window.__DSH_BOOT__`,
// serves `/plugins` combos, source maps, chunks and package assets, and
// contributes the boot rows to the index. The browser half (src/client/**)
// ships as the embedded DSH build.
package modules

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-modules"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
