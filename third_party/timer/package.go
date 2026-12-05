// Package timer is the Go port of DSH vendor/timer
// (@deepseek-ai/cordis-plugin-timer): the `timer` service whose timeouts,
// intervals, throttles and debounces belong to the calling fiber and are
// cancelled when it unloads.
package timer

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cordis-plugin-timer"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
