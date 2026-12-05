// Package goalrounddriver is the Go port of DSH
// packages/goal/goal-round-driver (@deepseek-ai/dsh-goal-round-driver):
// race-fenced same-session goal-round driving over the public agent, session,
// and goal services.
package goalrounddriver

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-goal-round-driver"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
