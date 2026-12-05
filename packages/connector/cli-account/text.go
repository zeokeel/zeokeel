// Port of DSH packages/connector/cli-account/src/text.ts.
//
// The text a plugin's Plugins page presenter returns, built from the plugin's
// dictionaries in every language they hold.

package cliaccount

import "regexp"

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// AccountText binds a plugin's dictionaries into the function its presenter
// writes text with; the browser resolves the result in its active language.
// The returned function renders one key in every language, replacing each
// `{name}` with params[name] and leaving a placeholder without a value as
// written.
func AccountText(dictionaries CliAccountDictionaries) CliAccountText {
	return func(key string, params map[string]string) LocalizedText {
		fill := func(template string) string {
			return placeholder.ReplaceAllStringFunc(template, func(match string) string {
				if value, ok := params[match[1:len(match)-1]]; ok {
					return value
				}
				return match
			})
		}
		text := map[string]any{}
		for language, dictionary := range dictionaries {
			text[language] = fill(dictionary[key])
		}
		text["en"] = fill(dictionaries["en"][key])
		return text
	}
}
