// Package dingtalk is the Go port of DSH packages/connector/dingtalk
// (@deepseek-ai/dsh-dingtalk): the DingTalk plugin — dws and its upstream
// skills installed from the pinned release into the DSH cache, dws's account
// on the Plugins page, and the `dingtalk` skill.
package dingtalk

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-dingtalk"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
