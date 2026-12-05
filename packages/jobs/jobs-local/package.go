// Package jobslocal is the Go port of DSH packages/jobs/jobs-local
// (@deepseek-ai/dsh-jobs-local): the process-local provider of the
// background-job capability seam (`ctx.jobs`), keeping every job — lifecycle
// state, the bounded output ring, and the model cursor — in memory.
package jobslocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-jobs-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
