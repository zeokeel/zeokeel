// Package sessiontitleallpromptsllm is the Go port of DSH
// packages/experimental/session-title-all-prompts-llm
// (@deepseek-ai/dsh-session-title-all-prompts-llm): the all-human-messages
// model provider for `sessionTitle`.
package sessiontitleallpromptsllm

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-title-all-prompts-llm"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
