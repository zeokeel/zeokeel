// Package toolworkflow is the Go port of DSH packages/workflow/tool-workflow
// (@deepseek-ai/dsh-tool-workflow): the model-facing `workflow` tool that runs
// a JavaScript orchestration script over `ctx.workflowEngine`.
package toolworkflow

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-workflow"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
