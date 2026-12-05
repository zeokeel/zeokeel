// Package uiworkspace is the Go port of the Host half of DSH
// packages/client/ui-workspace (@deepseek-ai/dsh-client-ui-workspace): the live Workspace navigation preferences Config.
// Browser code under src/client/** ships as the embedded DSH build.
package uiworkspace

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-workspace"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
