// Package uicontextmenu is the Go port of the Host half of DSH
// packages/client/ui-context-menu (@deepseek-ai/dsh-client-ui-context-menu): the browser menu preparation budget Config; menus belong to the Client.
// Browser code under src/client/** ships as the embedded DSH build.
package uicontextmenu

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-context-menu"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
