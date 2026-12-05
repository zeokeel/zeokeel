// Port of DSH packages/client/ui-account-notifications/src/index.ts (and the
// Config type of src/types.ts).
//
// Host Loader entry declaring the account notification polling interval;
// polling belongs to the Client.

package uiaccountnotifications

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-ui-account-notifications"

// Config is the initial polling interval synced to the browser; the upper
// bound is the browser timer limit.
var Config = schemastery.Object(
	schemastery.Field("notificationPollIntervalMs", schemastery.Natural().Min(1).Max(2_147_483_647).Default(600_000).Volatile()),
)

// Plugin registers the browser plugin without Host behavior; the Loader
// validates the entry's Config, and the browser face receives its volatile fields.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate has no Host behavior.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
