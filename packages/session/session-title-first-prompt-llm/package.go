// Package sessiontitlefirstpromptllm is the Go port of DSH
// packages/session/session-title-first-prompt-llm
// (@deepseek-ai/dsh-session-title-first-prompt-llm): the first-human-message
// model provider for `sessionTitle`.
package sessiontitlefirstpromptllm

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-title-first-prompt-llm"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
