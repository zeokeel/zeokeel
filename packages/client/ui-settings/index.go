// Port of DSH packages/client/ui-settings/src/index.ts.
//
// Host registration of shared Web and desktop developer-tool preferences.

package uisettings

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-settings"

// Config is the live preferences projected to the browser.
var Config = schemastery.Object(
	schemastery.Field("enabled", enabledSchema().Volatile()),
)

// Plugin is the ui-settings Host plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate keeps this instance off the generated Settings pages.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}
