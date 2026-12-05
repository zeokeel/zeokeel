// Package clientuiforge is the Go port of the Host half of DSH
// packages/experimental/client-ui-forge
// (@deepseek-ai/dsh-experimental-client-ui-forge): the `forgePanel` service and
// Remote namespace that show a Session's checkout, code host, change requests,
// review, local changes, and requested worktree. The browser half
// (src/client/**) ships from the published npm artifact.
package clientuiforge

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-client-ui-forge"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
