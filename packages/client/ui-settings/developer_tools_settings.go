// Port of DSH packages/client/ui-settings/src/developer-tools-settings.ts.
//
// Shared Web and desktop developer-tool preference stored by the Host.

package uisettings

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// DeveloperToolsNamespace is the namespace for developer UI and HTML preview capabilities.
const DeveloperToolsNamespace = "ui-settings"

// DeveloperToolsSettings is the persisted developer-tool choice.
type DeveloperToolsSettings struct {
	Enabled bool `json:"enabled"`
}

// enabledSchema is DSH `DeveloperToolsSettingsFields.enabled`: new
// installations and missing values enable the full interface.
func enabledSchema() *schemastery.Schema { return schemastery.Boolean().Default(true) }

// DeveloperToolsSettingsSchema is the schema for shared configuration values.
var DeveloperToolsSettingsSchema = schemastery.Object(schemastery.Field("enabled", enabledSchema()))
