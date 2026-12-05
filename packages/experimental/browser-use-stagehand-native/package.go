// Package browserusestagehandnative is the Go port of DSH
// packages/experimental/browser-use-stagehand-native
// (@deepseek-ai/dsh-experimental-browser-use-stagehand-native): Stagehand
// browser tools with separately configured native models, one browser runtime
// per live Session.
package browserusestagehandnative

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-browser-use-stagehand-native"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
