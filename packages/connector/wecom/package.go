// Package wecom is the Go port of DSH packages/connector/wecom
// (@deepseek-ai/dsh-wecom): the WeCom plugin — the `wecom` entry skill over
// the upstream wecom-cli guides, and the managed wecom-cli with its
// authorization on the Plugins page.
package wecom

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-wecom"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
