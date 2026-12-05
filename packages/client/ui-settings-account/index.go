// Port of DSH packages/client/ui-settings-account/src/index.ts.
//
// Host configuration for the account settings client.

package uisettingsaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-settings-account"

// Config is projected through the account plugin's shared form: public
// contact options and live device-local onboarding progress.
var Config = func() *schemastery.Schema {
	onboarding := OnboardingSettingsFields()
	props := []schemastery.Prop{
		schemastery.Field("contactFormUrl", contactFormURLSchema()),
		schemastery.Field("contactSource", contactSourceSchema()),
	}
	for _, key := range onboardingSettingsOrder {
		props = append(props, schemastery.Field(key, onboarding[key].Volatile()))
	}
	return schemastery.Object(props...)
}()

// Plugin publishes public questionnaire options before browser plugins activate.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate registers the settings presentation and the contact-config global row.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config ContactConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	_, err := webserver.OnIndexInject(ctx, func(table *webserver.IndexInjectionTable, _ webserver.PeerScope) {
		table.Push(webserver.IndexInjection{Kind: webserver.KindGlobal, Name: ContactConfigGlobal, Value: map[string]any{
			"contactFormUrl": config.ContactFormURL, "contactSource": config.ContactSource,
		}})
	})
	return err
}
