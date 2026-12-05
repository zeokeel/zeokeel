// Package uisettings is the Go port of the Host half of DSH
// packages/client/ui-settings (@deepseek-ai/dsh-client-ui-settings): the shared Web and desktop developer-tool preference.
// Browser code under src/client/** ships as the embedded DSH build.
package uisettings

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-settings"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
