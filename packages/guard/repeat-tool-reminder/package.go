// Package repeattoolreminder is the Go port of DSH
// packages/guard/repeat-tool-reminder (@deepseek-ai/dsh-repeat-tool-reminder):
// advisory reminders when an agent loops on identical tool calls.
package repeattoolreminder

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-repeat-tool-reminder"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
