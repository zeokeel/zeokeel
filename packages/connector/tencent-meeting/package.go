// Package tencentmeeting is the Go port of DSH packages/connector/tencent-meeting
// (@deepseek-ai/dsh-tencent-meeting): the Tencent Meeting plugin — the
// `tencent-meeting` entry skill over the upstream tmeet guide, and the
// managed tmeet with its account on the Plugins page.
package tencentmeeting

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tencent-meeting"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
