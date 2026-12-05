// Port of DSH packages/client/ui-theme/src/theme-settings.ts.

package uitheme

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ThemePreferences are the built-in preferences accepted at the registry and settings boundaries.
var ThemePreferences = []string{"light", "dark", "system"}

// Settings namespace and fields owned by the theme plugin.
const (
	ThemeSettingsNamespace = "ui-theme"
	ThemePreferenceField   = "preference"
	FontSizeField          = "fontSize"
)

// DefaultPreference is used when the user-settings document has no override.
const DefaultPreference = "system"

// Content font size bounds and default (px).
const (
	FontSizeMin     = 10
	FontSizeMax     = 22
	DefaultFontSize = 14
)

// FontRoles are the independently configurable font roles.
var FontRoles = []string{"text", "code", "terminal"}

// FontSizeSpec is one role's settings field, body variable, and integer px range.
type FontSizeSpec struct {
	Field    string
	Variable string
	Min      float64
	Max      float64
	Default  float64
}

// FontSizeSpecs are the font sizes by role.
var FontSizeSpecs = map[string]FontSizeSpec{
	"text":     {Field: FontSizeField, Variable: "--dsh-content-font-size", Min: FontSizeMin, Max: FontSizeMax, Default: DefaultFontSize},
	"code":     {Field: "codeFontSize", Variable: "--dsh-code-font-size", Min: 10, Max: 16, Default: 11},
	"terminal": {Field: "terminalFontSize", Variable: "--dsh-terminal-font-size", Min: 10, Max: 20, Default: 13},
}

// FontSizes are integer px font sizes by role.
type FontSizes map[string]float64

// DefaultFontSizes are the default font sizes by role.
func DefaultFontSizes() FontSizes {
	return FontSizes{"text": FontSizeSpecs["text"].Default, "code": FontSizeSpecs["code"].Default, "terminal": FontSizeSpecs["terminal"].Default}
}

// FontFamilyFields are the settings fields carrying each role's font-family list.
var FontFamilyFields = map[string]string{"text": "textFontFamily", "code": "codeFontFamily", "terminal": "terminalFontFamily"}

// FontFamilyVariable is the body variable carrying one role's normalized font list.
func FontFamilyVariable(kind string) string { return "--dsh-font-family-" + kind }

// FontFamilies are normalized CSS font-family lists by role; "" selects the built-in stack.
type FontFamilies map[string]string

// ThemeSettings is the durable theme section shared by the Host schema and the browser scope.
type ThemeSettings struct {
	Preference         string  `json:"preference"`
	FontSize           float64 `json:"fontSize"`
	CodeFontSize       float64 `json:"codeFontSize"`
	TerminalFontSize   float64 `json:"terminalFontSize"`
	TextFontFamily     string  `json:"textFontFamily"`
	CodeFontFamily     string  `json:"codeFontFamily"`
	TerminalFontFamily string  `json:"terminalFontFamily"`
}

// FontSizeSchema is the integer px schema for one role's font size.
func FontSizeSchema(spec FontSizeSpec) *schemastery.Schema {
	return schemastery.Number().Step(1).Min(spec.Min).Max(spec.Max).Default(spec.Default)
}

// SectionFontSizes collects every role's size from a settings section.
func SectionFontSizes(section ThemeSettings) FontSizes {
	return FontSizes{"text": section.FontSize, "code": section.CodeFontSize, "terminal": section.TerminalFontSize}
}

// IsFontSize reports whether px is an accepted size for role.
func IsFontSize(role string, px float64) bool {
	spec := FontSizeSpecs[role]
	return px == math.Trunc(px) && !math.IsInf(px, 0) && px >= spec.Min && px <= spec.Max
}

// ThemeSettingsSchema is the durable theme schema.
var ThemeSettingsSchema = schemastery.Object(
	schemastery.Field(ThemePreferenceField, schemastery.Union(anyStrings(ThemePreferences)...).Default(DefaultPreference)),
	schemastery.Field(FontSizeField, FontSizeSchema(FontSizeSpecs["text"])),
	schemastery.Field(FontSizeSpecs["code"].Field, FontSizeSchema(FontSizeSpecs["code"])),
	schemastery.Field(FontSizeSpecs["terminal"].Field, FontSizeSchema(FontSizeSpecs["terminal"])),
	schemastery.Field(FontFamilyFields["text"], schemastery.String().Default("")),
	schemastery.Field(FontFamilyFields["code"], schemastery.String().Default("")),
	schemastery.Field(FontFamilyFields["terminal"], schemastery.String().Default("")),
)

func anyStrings(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

// genericFamilies are the CSS generic and system family keywords, which stay unquoted.
var genericFamilies = map[string]bool{
	"serif": true, "sans-serif": true, "monospace": true, "cursive": true, "fantasy": true, "system-ui": true,
	"ui-serif": true, "ui-sans-serif": true, "ui-monospace": true, "ui-rounded": true, "emoji": true, "math": true,
	"fangsong": true, "-apple-system": true, "blinkmacsystemfont": true,
}

// isJSSpace reports JavaScript `\s` / String#trim whitespace.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// NormalizeFontFamily normalizes user input into a CSS font-family list.
// Names are comma separated; quotes, backslashes, angle brackets, and control
// characters are dropped, and every non-generic name is double-quoted.
func NormalizeFontFamily(value string) string {
	var names []string
	for _, raw := range strings.Split(value, ",") {
		var b strings.Builder
		space := false
		for _, r := range raw {
			if r == '"' || r == '\'' || r == '\\' || r == '<' || r == '>' || r <= 0x1f || r == 0x7f {
				continue
			}
			if isJSSpace(r) {
				if !space {
					b.WriteByte(' ')
				}
				space = true
				continue
			}
			space = false
			b.WriteRune(r)
		}
		name := strings.TrimFunc(b.String(), isJSSpace)
		if name == "" {
			continue
		}
		if genericFamilies[strings.ToLower(name)] {
			names = append(names, name)
		} else {
			names = append(names, `"`+name+`"`)
		}
	}
	return strings.Join(names, ", ")
}

// IsThemePreference narrows one wire or registry value to a persistable preference.
func IsThemePreference(value any) bool {
	s, ok := value.(string)
	if !ok {
		return false
	}
	for _, preference := range ThemePreferences {
		if preference == s {
			return true
		}
	}
	return false
}

// jsQuote is JavaScript JSON.stringify for one string.
func jsQuote(s string) string {
	const hex = "0123456789abcdef"
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hex[r>>4])
				b.WriteByte(hex[r&0xf])
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
