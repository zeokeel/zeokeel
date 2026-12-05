// Package subagentcodex is the Go port of DSH
// packages/subagent/subagent-codex (@deepseek-ai/dsh-subagent-codex): a
// profile-named one-shot Codex subagent provider that drives the official
// `codex app-server --stdio` protocol.
//
// The provider advertises NO parent-enforced start capabilities (an
// out-of-process child cannot honor them), starts a fresh app-server per run,
// publishes only after `initialize` and an ephemeral `thread/start`, and
// disposes to whole-range quiescence.
package subagentcodex

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-codex"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
