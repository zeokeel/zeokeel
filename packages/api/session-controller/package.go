// Package sessioncontroller is the Go port of the Host half of DSH
// packages/api/session-controller (@deepseek-ai/dsh-api-session-controller):
// the `session` Remote namespace — cold Session reads, explicit Agent
// commands, and live control state. Browser code under src/client/** is not
// ported.
package sessioncontroller

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-session-controller"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
