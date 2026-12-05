// Go-only: Loader registration of the DSH package
// @deepseek-ai/dsh-llm-pi-ai and its `/provider` export.

package llmpiai

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-pi-ai"

// ProviderRowPackageName is the provider-row export.
const ProviderRowPackageName = PackageName + "/provider"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
	registry.Register(ProviderRowPackageName, func() cordis.Plugin { return &ProviderRow{} })
}
