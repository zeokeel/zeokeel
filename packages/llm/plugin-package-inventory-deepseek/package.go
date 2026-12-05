// Package pluginpackageinventorydeepseek is the Go port of DSH
// packages/llm/plugin-package-inventory-deepseek
// (@deepseek-ai/dsh-plugin-package-inventory-deepseek): the active
// Loader-backed plugin package inventory contributed to official DeepSeek LLM
// API requests.
package pluginpackageinventorydeepseek

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-plugin-package-inventory-deepseek"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
