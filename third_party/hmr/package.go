// Package hmr is the Go port of DSH vendor/hmr
// (@deepseek-ai/cordis-plugin-hmr): the Cordis `hmr` service that watches
// module roots and replaces changed plugin modules in place.
//
// Go deviation (PORTING.md §7): plugins are compiled in and the embedded
// artifacts never change, so the service carries DSH's Config, `baseDir`
// and event names but installs no watcher and emits no events.
package hmr

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/cordis-plugin-hmr"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
