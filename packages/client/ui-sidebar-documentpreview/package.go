// Package uisidebardocumentpreview is the Go port of the Host half of DSH
// packages/client/ui-sidebar-documentpreview (@deepseek-ai/dsh-client-ui-sidebar-documentpreview): the browser document preview limits Config; previews belong to the Client.
// Browser code under src/client/** ships as the embedded DSH build.
package uisidebardocumentpreview

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-sidebar-documentpreview"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
