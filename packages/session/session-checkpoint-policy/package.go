// Package sessioncheckpointpolicy is the Go port of DSH
// packages/session/session-checkpoint-policy
// (@deepseek-ai/dsh-session-checkpoint-policy): semantic session durability
// checkpoints before model requests and tool side effects.
package sessioncheckpointpolicy

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-session-checkpoint-policy"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
