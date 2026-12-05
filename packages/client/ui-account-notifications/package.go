// Package uiaccountnotifications is the Go port of the Host half of DSH
// packages/client/ui-account-notifications (@deepseek-ai/dsh-client-ui-account-notifications): the account notification polling interval Config synced to the browser; polling belongs to the Client.
// Browser code under src/client/** ships as the embedded DSH build.
package uiaccountnotifications

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-account-notifications"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
