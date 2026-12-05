// Port of DSH packages/client/ui-settings-general/src/index.ts.
//
// Welcome acknowledgement stored in the plugin configuration. src/types.ts
// holds type-only Electron update declarations used by the browser.

package uisettingsgeneral

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-settings-general"

// Config is the live welcome preference.
var Config = schemastery.Object(
	schemastery.Field("welcomeNoticeVersion", schemastery.String().Volatile()),
)

// Plugin is the ui-settings-general Host plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate keeps this instance off the generated Settings pages.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}
