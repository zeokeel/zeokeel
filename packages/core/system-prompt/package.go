// Package systemprompt is the Go port of DSH packages/core/system-prompt
// (@deepseek-ai/dsh-system-prompt): the `systemPrompt` registry for ordered
// system sections, dynamic runtime context, tool schemas, and prompt
// variables, and the admission of assembled sections into a Session's
// `system/message` history.
package systemprompt

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-system-prompt"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
