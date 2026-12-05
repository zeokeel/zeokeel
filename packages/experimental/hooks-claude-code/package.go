// Package hooksclaudecode is the Go port of DSH
// packages/experimental/hooks-claude-code (@deepseek-ai/dsh-hooks-claude-code):
// the bridge that runs a user's existing Claude Code `hooks.json` / settings
// hooks on the harness interception seams, with Claude's stdin payloads,
// environment, `${CLAUDE_PLUGIN_ROOT}` substitution, matcher semantics, and
// decision mapping.
package hooksclaudecode

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-hooks-claude-code"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
