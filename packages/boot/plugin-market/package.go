// Package pluginmarket ports DSH packages/boot/plugin-market
// (@deepseek-ai/dsh-plugin-market): the Host reader of the plugin market
// indexes a profile configures, for the Web Discover tab and the
// `plugin_market` agent tool. It fetches and validates HTTP(S) and Git
// indexes, searches them, annotates entries with the profile's installation
// facts, and reads entry detail documents with the images beside them.
//
// Installation itself stays with `pluginManager`, which in this build refuses
// it (HANDOFF §7 D6); see PARITY.md.
package pluginmarket

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package name and the Loader row name.
const PackageName = "@deepseek-ai/dsh-plugin-market"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
	// The model-facing tool is a subpath entry with its own Loader row
	// (`@deepseek-ai/dsh-plugin-market/tools`).
	registry.Register(ToolsPackageName, func() cordis.Plugin { return &ToolsPlugin{} })
}
