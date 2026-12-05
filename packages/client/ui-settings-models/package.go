// Package uisettingsmodels is the Go port of the Host half of DSH
// packages/client/ui-settings-models (@deepseek-ai/dsh-client-ui-settings-models): the Models credential-onboarding Config synced to the browser; onboarding belongs to the Client.
// Browser code under src/client/** ships as the embedded DSH build.
package uisettingsmodels

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-settings-models"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
