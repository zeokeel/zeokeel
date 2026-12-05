// Package browseruse is the Go port of DSH packages/browser-use/browser-use
// (@deepseek-ai/dsh-browser-use): the exclusive named registration for the
// browser-use capability (service `browserUse`).
package browseruse

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-browser-use"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
