// Package subagentclaudecode is the Go port of DSH
// packages/subagent/subagent-claude-code (@deepseek-ai/dsh-subagent-claude-code):
// a profile-named one-shot Claude Code subagent provider.
//
// Every accepted run invokes the Claude Code CLI in the delegating Session's
// workspace under the shared subprocess owner and maps only a strict success
// result to completion.
package subagentclaudecode

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-claude-code"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
