// Package creationrecommendations is the Go port of DSH
// packages/extensions/creation-recommendations
// (@deepseek-ai/dsh-creation-recommendations): explicit interface needs
// become independently installed plugins after a click on a
// `create_personalized_page` card.
package creationrecommendations

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-creation-recommendations"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
