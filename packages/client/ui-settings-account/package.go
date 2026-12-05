// Package uisettingsaccount is the Go port of the Host half of DSH
// packages/client/ui-settings-account (@deepseek-ai/dsh-client-ui-settings-account): the account settings Config: public contact options published before browser plugins activate, and live device-local onboarding progress.
// Browser code under src/client/** ships as the embedded DSH build.
package uisettingsaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-settings-account"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
