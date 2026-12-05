// Package computeruse is the Go port of DSH packages/computer-use/computer-use
// (@deepseek-ai/dsh-computer-use): the exclusive named registration for the
// computer-use capability (service `computerUse`).
package computeruse

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-computer-use"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
