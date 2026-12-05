// Package terminalcontroller is the Go port of the Host half of DSH
// packages/api/terminal-controller (@deepseek-ai/dsh-api-terminal-controller):
// Session-owned interactive terminals with shell discovery, screen recovery
// and typed Remote control (the `terminal` namespace). Browser code under
// src/client/** is not ported.
package terminalcontroller

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-terminal-controller"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
