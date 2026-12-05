// Package userquestions is the Go port of DSH
// packages/interaction/user-questions (@deepseek-ai/dsh-user-questions): the
// UI-backed `ctx.userQuestions` service that pauses an agent tool call until
// the human answers, the Agent-scoped `user-questions/request` answerer
// waterfall, foreground timed waits with Client claims, late replies to
// continued questions, and the `userQuestions` Session projection.
package userquestions

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-user-questions"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
