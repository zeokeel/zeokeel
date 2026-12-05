// Package terminalbash is the Go port of DSH packages/terminal/terminal-bash
// (@deepseek-ai/dsh-terminal-bash): the persistent shell PTY backend over the
// subprocess terminal primitive, shared sandbox policy, bounded output, and
// provider-owned session cleanup. It registers a `terminals` backend (type
// `shell` by default) for the bash and pwsh dialects.
package terminalbash

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-terminal-bash"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
