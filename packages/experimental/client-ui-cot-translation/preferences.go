// Port of DSH packages/experimental/client-ui-cot-translation/src/preferences.ts:
// shared validation for Host configuration and browser preference drafts.

package cottranslation

import "regexp"

// LanguagePreferencePattern is the language preference accepted by both Host
// configuration and browser drafts.
var LanguagePreferencePattern = regexp.MustCompile(`^(?:auto|[a-zA-Z]{2,8}(?:-[a-zA-Z0-9]{1,8})*)$`)

// ProviderPreferences are the explicit provider choices accepted by Host
// configuration and browser drafts.
var ProviderPreferences = []string{"bing", "google", "deepseek-account", "deepseek-official"}
