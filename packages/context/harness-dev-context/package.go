// Package harnessdevcontext is the Go port of DSH
// packages/context/harness-dev-context (@deepseek-ai/dsh-harness-dev-context):
// model context for an agent that can inspect and extend the harness serving
// its Web GUI.
package harnessdevcontext

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-harness-dev-context"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
