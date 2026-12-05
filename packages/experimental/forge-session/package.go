// Package forgesession is the Go port of DSH
// packages/experimental/forge-session (@deepseek-ai/dsh-experimental-forge-session):
// it binds change requests to the Session that created, pushed, or tracked
// them, and watches the bound ones.
package forgesession

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-forge-session"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
