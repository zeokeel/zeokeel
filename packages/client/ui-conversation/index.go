// Port of DSH packages/client/ui-conversation/src/index.ts (and the Config
// type of src/types.ts).
//
// Browser conversation preferences.

package uiconversation

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-conversation"

// Config is the live preferences projected to the browser.
var Config = schemastery.Object(
	schemastery.Field(BusyEnterField, busyEnterSchema().Volatile()),
	schemastery.Field("maxConcurrentFileUploads", schemastery.Natural().Min(1).Default(2).Volatile()),
)

// Plugin registers browser conversation preferences.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate keeps this instance off the generated Settings pages.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}
