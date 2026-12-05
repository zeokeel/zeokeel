// Package pluginrecommendations is the Go port of DSH
// packages/extensions/plugin-recommendations
// (@deepseek-ai/dsh-plugin-recommendations): explicit-need official plugin
// recommendations through an `enable_official_plugin` card.
package pluginrecommendations

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-plugin-recommendations"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
