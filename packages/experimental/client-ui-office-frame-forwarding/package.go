// Package officeframeforwarding is the Go port of the Host half of DSH
// packages/experimental/client-ui-office-frame-forwarding
// (@deepseek-ai/dsh-client-ui-office-frame-forwarding): the `officePreview`
// service and Remote namespace that open Session Office files read-only in a
// native Kit engine and render them through frame-forwarding channels. The
// browser half (src/client/**) ships from the published npm artifact.
package officeframeforwarding

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-office-frame-forwarding"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
