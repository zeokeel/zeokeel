// Port of DSH packages/client/ui-sidebar-documentpreview/src/index.ts.
//
// Host Loader entry declaring the browser document preview limits; previews
// belong to the Client.

package uisidebardocumentpreview

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-ui-sidebar-documentpreview"

// maxSafeInteger is JavaScript Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 9007199254740991

func limit(max, def float64) *schemastery.Schema {
	return schemastery.Natural().Min(1).Max(max).Default(def)
}

// Config is the deployment limits synced to the browser, which applies them
// when the plugin activates.
var Config = schemastery.Object(
	schemastery.Field("office", schemastery.Object(
		schemastery.Field("maxCachedEntries", limit(maxSafeInteger, OfficeDefaults.MaxCachedEntries)),
		schemastery.Field("maxCachedBytes", limit(maxSafeInteger, OfficeDefaults.MaxCachedBytes)),
		schemastery.Field("maxPending", limit(maxSafeInteger, OfficeDefaults.MaxPending)),
		schemastery.Field("maxReaders", limit(maxSafeInteger, OfficeDefaults.MaxReaders)),
	).Default(map[string]any{}).Volatile()),
	schemastery.Field("excel", schemastery.Object(
		schemastery.Field("maxBytes", limit(maxSafeInteger, ExcelDefaults.MaxBytes)),
		schemastery.Field("maxCells", limit(maxSafeInteger, ExcelDefaults.MaxCells)),
		schemastery.Field("timeoutMs", limit(2_147_483_647, ExcelDefaults.TimeoutMs)),
	).Default(map[string]any{}).Volatile()),
)

// Plugin registers the browser plugin without Host behavior.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate has no Host behavior.
func (*Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
