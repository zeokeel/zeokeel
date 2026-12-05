// Package workingdirectory is the Go port of DSH
// packages/session/working-directory (@deepseek-ai/dsh-working-directory):
// Session working directories with durable changes and model context
// (`ctx.workingDirectory`, the `workingDirectory` projection, and the
// required `working-directory:current` runtime context).
package workingdirectory

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-working-directory"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
