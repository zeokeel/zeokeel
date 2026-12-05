// Package tooljobs is the Go port of DSH packages/jobs/tool-jobs
// (@deepseek-ai/dsh-tool-jobs): the model-facing `job_output`, `job_list`,
// and `job_kill` tools over `ctx.jobs`, plus completion-notice delivery.
package tooljobs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-jobs"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
