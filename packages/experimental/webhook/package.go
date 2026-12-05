// Package webhook is the Go port of DSH packages/experimental/webhook
// (@deepseek-ai/dsh-webhook): a fire-and-forget webhook rule runtime whose sole
// built-in action creates a Workspace-backed Session.
package webhook

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-webhook"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
