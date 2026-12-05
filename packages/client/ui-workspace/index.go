// Port of DSH packages/client/ui-workspace/src/index.ts (and the Config type
// of src/types.ts).
//
// Workspace picker plugin, node half. The Host behavior is this plugin's
// configuration: its volatile fields are the live values the browser receives
// through its synced Config.

package uiworkspace

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-ui-workspace"

// Config is the live Workspace navigation preferences projected to the browser.
var Config = schemastery.Object(
	schemastery.Field("recentViewLimit", schemastery.Natural().Default(10).Volatile()),
)

// Plugin registers the browser plugin without Host behavior.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate has no Host behavior.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
