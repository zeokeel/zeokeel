// Package sessionlogdeepseek is the Go port of DSH
// packages/session/session-log-deepseek (@deepseek-ai/dsh-session-log-deepseek):
// the incremental `dsh_session_log` contribution to official DeepSeek LLM API
// requests, plus the subagent attribution headers. Accepted sequence
// watermarks live in the canonical Session log
// (`session-log-deepseek/delivery-accepted`), so restart recovery
// conservatively resends uncertain tails without another store.
package sessionlogdeepseek

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-log-deepseek"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
