// Package timeoutpolicy is the Go port of DSH packages/guard/timeout-policy
// (@deepseek-ai/dsh-tool-call-timeout-policy): a `tools/execute` wrapper that
// arms a per-tool deadline on exec.Signal and returns TOOL_TIMEOUT when it
// wins.
package timeoutpolicy

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-call-timeout-policy"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
