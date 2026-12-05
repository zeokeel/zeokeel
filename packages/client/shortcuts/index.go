// Port of DSH packages/client/shortcuts/src/index.ts.

package shortcuts

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the fixed shortcut sequence timing.
type Config = ShortcutsConfig

// ConfigSchema is DSH `Config`: sequence timing synced to the browser; the
// upper bound keeps expiry within the browser timer limit.
var ConfigSchema = schemastery.Object(
	schemastery.Field("stopSequenceMs", schemastery.Natural().Min(1).Max(2_147_483_646).Default(500).Volatile()),
)

// Plugin is the Host plugin of the shortcuts row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the browser plugin without Host behavior; the Loader
// validates the entry's Config, and the browser face receives its volatile fields.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
