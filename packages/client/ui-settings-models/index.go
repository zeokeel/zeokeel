// Port of DSH packages/client/ui-settings-models/src/index.ts (and the Config
// type of src/types.ts).
//
// Host Loader entry declaring the Models credential-onboarding choice;
// onboarding belongs to the Client.

package uisettingsmodels

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-ui-settings-models"

// Config is the credential-onboarding choice synced to the browser.
var Config = schemastery.Object(
	schemastery.Field("credentialOnboarding", schemastery.Boolean().Default(true).Volatile()),
)

// Plugin registers the browser plugin without Host behavior.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate has no Host behavior.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
