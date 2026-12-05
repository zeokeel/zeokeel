// Package llmdeepseekaccount is the Go port of DSH
// packages/llm/llm-deepseek-account (@deepseek-ai/dsh-llm-deepseek-account):
// account-token authentication, the account `/models` listing, model
// overrides, version gating, and sign-out task cancellation for the
// `deepseek-account` route.
package llmdeepseekaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-deepseek-account"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
