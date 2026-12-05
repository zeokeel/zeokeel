// Package uisettingsgeneral is the Go port of the Host half of DSH
// packages/client/ui-settings-general (@deepseek-ai/dsh-client-ui-settings-general): the live welcome-notice acknowledgement Config.
// Browser code under src/client/** ships as the embedded DSH build.
package uisettingsgeneral

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-settings-general"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
