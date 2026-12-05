// Package pluginmanager ports DSH packages/boot/plugin-manager
// (@deepseek-ai/dsh-plugin-manager): current-profile plugin and bundle
// management over the profile's own files.
//
// Only the source-plugin model is ported (HANDOFF §7 D6): the manager lists
// the rows the compiled-in registry mounted, enables and disables them,
// selects and deselects bundle layers, and refuses installation, removal,
// updates, and the marketplace with DSH's failure shapes. The pnpm-backed
// half of the DSH package (package operations, install controls, plugin
// references) is not ported; bundle detail documents are served for installed
// bundles, never from the npm file CDNs; see PARITY.md.

package pluginmanager

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package name and the Loader row name.
const PackageName = "@deepseek-ai/dsh-plugin-manager"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
	// The model-facing tool is a subpath entry with its own Loader row
	// (`@deepseek-ai/dsh-plugin-manager/tools`).
	registry.Register(ToolsPackageName, func() cordis.Plugin { return &ToolsPlugin{} })
}
