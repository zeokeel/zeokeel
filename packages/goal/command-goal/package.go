// Package commandgoal is the Go port of DSH packages/goal/command-goal
// (@deepseek-ai/dsh-command-goal): the human-facing `/goal` command over the
// persisted same-session goal domain.
package commandgoal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-command-goal"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
