// Package sessionreference is the Go port of DSH
// packages/context/session-reference (@deepseek-ai/dsh-session-reference):
// cross-session snapshot preparation behind `ctx.sessionReferenceResolver`.
package sessionreference

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-reference"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
