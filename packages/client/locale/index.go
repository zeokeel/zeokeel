// Port of DSH packages/client/locale/src/index.ts.

package locale

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Config holds the runtime preferences projected to the browser.
type Config struct {
	// Preference is the explicit locale; an undefined value follows the browser.
	Preference *cosmokit.Volatile `json:"preference"`
}

// ConfigSchema is DSH `Config`: live preferences projected to the browser.
var ConfigSchema = schemastery.Object(
	schemastery.Field(LocalePreferenceField, LocaleSettingsFields()[LocalePreferenceField].Volatile()),
)

// Plugin is the Host plugin of the locale row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the optional settings presentation (DSH `apply`); Host
// preferences are consumed through the configuration form projection.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}
