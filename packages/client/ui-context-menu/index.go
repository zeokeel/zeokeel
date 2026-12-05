// Port of DSH packages/client/ui-context-menu/src/index.ts (and the Config
// type of src/types.ts).
//
// Host Loader entry declaring the browser menu preparation budget; menus
// belong to the Client.

package uicontextmenu

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-ui-context-menu"

// Config is the live preparation budget synced to the browser.
var Config = schemastery.Object(
	schemastery.Field("resolutionTimeoutMs", schemastery.Natural().Min(1).Default(1000).Volatile()),
)

// Plugin registers the browser plugin without Host behavior.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate has no Host behavior.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
