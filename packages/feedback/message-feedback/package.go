// Package messagefeedback is the Go port of DSH
// packages/feedback/message-feedback (@deepseek-ai/dsh-message-feedback):
// canonical Session-log feedback for finalized assistant messages, served as
// the `messageFeedback` Host Remote.
package messagefeedback

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-message-feedback"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
