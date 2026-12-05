// Package tokenmeter is the Go port of DSH packages/llm/token-meter
// (@deepseek-ai/dsh-token-meter): the replay-aware token measurement service
// (`ctx.tokenMeter`) plus its four session-projection units (tokenUsage,
// contextPressure, contextBreakdown, tokenMeasurement).
package tokenmeter

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-token-meter"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
