// Port of DSH packages/client/ui-chat/src/index.ts.
//
// Host registration for browser Chat preferences.

package uichat

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-chat"

// Config is the live preferences projected to the browser.
var Config = func() *schemastery.Schema {
	fields := ChatSettingsFields()
	return schemastery.Object(
		schemastery.Field(TranscriptViewField, fields[TranscriptViewField].Volatile()),
		schemastery.Field("collapseTiming", fields[CollapseTimingField].Volatile()),
		schemastery.Field("foldedReplies", fields[FoldedRepliesField].Volatile()),
		schemastery.Field("performanceUsage", fields["performanceUsage"].Volatile()),
		schemastery.Field("linkOpening", fields["linkOpening"].Volatile()),
	)
}()

// Plugin is the ui-chat Host plugin: Host preferences are consumed through
// the configuration form projection.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate keeps this instance off the generated Settings pages.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)})
}
