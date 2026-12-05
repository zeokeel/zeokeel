// Port of DSH packages/client/locale/src/locale-settings.ts.

package locale

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// LocaleSettingsNamespace is the settings namespace owned by the locale plugin.
const LocaleSettingsNamespace = "locale"

// LocalePreferenceField carries an explicit locale selection; absence delegates to the browser.
const LocalePreferenceField = "preference"

// LocaleIDPattern is the source of the accepted BCP 47-style language id
// pattern (DSH `/^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$/u`).
const LocaleIDPattern = `^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$`

// LocaleIDs are the baseline locales required by typed namespace dictionary registration.
var LocaleIDs = []string{"zh", "en"}

// LocaleSettings is the durable locale section shared by the Host schema and the browser scope.
type LocaleSettings struct {
	// Preference is the explicit locale selection; empty delegates to the browser.
	Preference string `json:"preference,omitempty"`
}

// LocaleSettingsFields returns the durable locale field schemas (fresh nodes per call).
func LocaleSettingsFields() map[string]*schemastery.Schema {
	return map[string]*schemastery.Schema{
		LocalePreferenceField: schemastery.String().Pattern(LocaleIDPattern, "u").Required(false),
	}
}

// LocaleSettingsSchema is the schema for the shared locale preference.
var LocaleSettingsSchema = schemastery.Object(
	schemastery.Field(LocalePreferenceField, LocaleSettingsFields()[LocalePreferenceField]),
)
