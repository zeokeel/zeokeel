// Package terminal is the Go port of DSH packages/terminal/terminal
// (@deepseek-ai/dsh-terminal): the owner-scoped persistent PTY session
// registry (`ctx.terminals`). Backends own terminal mechanics while this
// service owns ids, publication, authorization, and awaited cleanup.
package terminal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-terminal"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
