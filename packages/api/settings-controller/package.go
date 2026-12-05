// Package settingscontroller is the Go port of DSH
// packages/api/settings-controller (@deepseek-ai/dsh-api-settings-controller):
// the Host Remote owner of the configuration surfaces. It serves two
// namespaces over the settings-domain seams — `settings`, the redacted reads
// and writes of `ctx.settings`, and `credentials`, the reference half of
// `ctx.credentials` mounted from here as its own plugin.
package settingscontroller

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-settings-controller"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
