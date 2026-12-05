// Package userapproval is the Go port of DSH packages/interaction/user-approval
// (@deepseek-ai/dsh-user-approval): the user-approval seam (`ctx.approval`) —
// one-shot permission decisions dispatched to composed answerers over the
// Agent-scoped `approval/request` waterfall, fail-closed by default, with the
// per-session `approval/policy` override and its audit pair.
package userapproval

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-user-approval"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
