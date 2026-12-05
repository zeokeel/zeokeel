// Package feishu is the Go port of DSH packages/connector/feishu
// (@deepseek-ai/dsh-feishu): the Feishu plugin — the managed lark-cli with
// its account on the Plugins page, and the packaged `feishu` skill that
// indexes the guides embedded in that CLI.
package feishu

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-feishu"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
