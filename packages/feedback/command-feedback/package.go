// Package commandfeedback is the Go port of DSH
// packages/feedback/command-feedback (@deepseek-ai/dsh-command-feedback):
// Session feedback — the `feedback/record` event, its command-independent
// producer, the `sessionFeedback` Host Remote, and the `/feedback` command.
package commandfeedback

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-command-feedback"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
