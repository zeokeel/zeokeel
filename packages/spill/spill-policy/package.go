// Package spillpolicy is the Go port of DSH packages/spill/spill-policy
// (@deepseek-ai/dsh-spill-policy): token-budgeted retention of tool results
// with recoverable text and image paths.
package spillpolicy

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-spill-policy"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
