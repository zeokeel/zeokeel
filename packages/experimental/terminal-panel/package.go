// Package terminalpanel is the Go port of DSH packages/experimental/terminal-panel
// (@deepseek-ai/dsh-terminal-panel): a terminal registry backend whose sessions
// are Agent terminals in the Session's sidebar, read-only model tools for the
// terminals the user controls, and guidance for both. The browser half (the
// sidebar terminal surface) is `@deepseek-ai/dsh-client-ui-sidebar-terminal`'s
// published bundle; this package owns no Remote method of its own.
package terminalpanel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-terminal-panel"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
