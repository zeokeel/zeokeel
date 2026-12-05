// Package workflowptc is the Go port of DSH packages/workflow/workflow-ptc
// (@deepseek-ai/dsh-workflow-ptc): workflow orchestration through the shared
// sandboxed Node PTC executor. The guest half (script VM helpers) is DSH's
// published `lib/index.js` guest source, embedded byte-identically and run by
// the PTC Node runtime (PORTING §7).
package workflowptc

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-workflow-ptc"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
