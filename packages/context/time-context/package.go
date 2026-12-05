// Package timecontext is the Go port of DSH packages/context/time-context
// (@deepseek-ai/dsh-time-context): opt-in request clock context. Eligible
// steps add durable, source-attributed time readings to the request history.
package timecontext

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-time-context"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
