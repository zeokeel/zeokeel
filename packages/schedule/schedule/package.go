// Package schedule is the Go port of DSH packages/schedule/schedule
// (@deepseek-ai/dsh-schedule): host-wide durable reminders with shared human
// and model management, delivered to existing or newly created Sessions.
//
// The DSH package is one Loader row plus one subpath export used by browser
// code (`./client`, a type re-export). This package registers the row and
// exports the same vocabulary for Go consumers.
package schedule

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-schedule"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
