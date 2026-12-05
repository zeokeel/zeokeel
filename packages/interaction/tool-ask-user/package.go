// Package toolaskuser is the Go port of DSH
// packages/interaction/tool-ask-user (@deepseek-ai/dsh-tool-ask-user): the
// model-facing `ask_user_question` tool over the `ctx.userQuestions`
// capability seam.
package toolaskuser

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-ask-user"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
