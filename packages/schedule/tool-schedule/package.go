// Package toolschedule is the Go port of DSH packages/schedule/tool-schedule
// (@deepseek-ai/dsh-tool-schedule): the model-facing `schedule_create`,
// `schedule_list`, `schedule_view`, and `schedule_edit` tools over the Host
// `ctx.schedule` service.
package toolschedule

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-schedule"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
