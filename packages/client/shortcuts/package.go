// Package shortcuts is the Go port of the Host half of DSH
// packages/client/shortcuts (@deepseek-ai/dsh-client-shortcuts): the Loader
// row declaring the browser's shortcut sequence timing, and the `./protocol`
// export (physical-key bindings, preference documents, serialized
// persistence) that DSH shares between the Client and Desktop main.
package shortcuts

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name and the Loader row name.
const PackageName = "@deepseek-ai/dsh-client-shortcuts"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
