// Port of DSH vendor/cosmokit/src/string.ts.

package cosmokit

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Capitalize uppercases the first character.
func Capitalize(source string) string {
	units := utf16.Encode([]rune(source))
	if len(units) == 0 {
		return source
	}
	return strings.ToUpper(string(utf16.Decode(units[:1]))) + string(utf16.Decode(units[1:]))
}

// Uncapitalize lowercases the first character.
func Uncapitalize(source string) string {
	units := utf16.Encode([]rune(source))
	if len(units) == 0 {
		return source
	}
	return strings.ToLower(string(utf16.Decode(units[:1]))) + string(utf16.Decode(units[1:]))
}

var camelPattern = regexp.MustCompile(`[_-][a-z]`)

// CamelCase converts dash or underscore delimited text to camelCase (alias
// Camelize).
func CamelCase(source string) string {
	return camelPattern.ReplaceAllStringFunc(source, func(match string) string {
		return strings.ToUpper(match[1:])
	})
}

// Camelize is the DSH alias of CamelCase.
func Camelize(source string) string { return CamelCase(source) }

const (
	stateDelim = iota
	stateUpper
	stateLower
)

func tokenize(source string, delimiters []uint16, delimiter uint16) string {
	units := utf16.Encode([]rune(source))
	output := make([]uint16, 0, len(units)+4)
	state := stateDelim
	for i, code := range units {
		switch {
		case code >= 65 && code <= 90:
			if state == stateUpper {
				if i+1 < len(units) && units[i+1] >= 97 && units[i+1] <= 122 {
					output = append(output, delimiter)
				}
				output = append(output, code+32)
			} else {
				if state != stateDelim {
					output = append(output, delimiter)
				}
				output = append(output, code+32)
			}
			state = stateUpper
		case code >= 97 && code <= 122:
			output = append(output, code)
			state = stateLower
		case containsUnit(delimiters, code):
			if state != stateDelim {
				output = append(output, delimiter)
			}
			state = stateDelim
		default:
			output = append(output, code)
		}
	}
	return string(utf16.Decode(output))
}

func containsUnit(list []uint16, unit uint16) bool {
	for _, item := range list {
		if item == unit {
			return true
		}
	}
	return false
}

// ParamCase converts text to dash-delimited parameter case (alias Hyphenate).
func ParamCase(source string) string { return tokenize(source, []uint16{45, 95}, 45) }

// SnakeCase converts text to underscore-delimited snake case.
func SnakeCase(source string) string { return tokenize(source, []uint16{45, 95}, 95) }

// Hyphenate is the DSH alias of ParamCase.
func Hyphenate(source string) string { return ParamCase(source) }

var identifierPattern = regexp.MustCompile(`(?i)^[a-z_$][\w$]*$`)

// FormatProperty formats a property key as a JavaScript member access suffix:
// `.key` for identifiers, `["key"]` otherwise.
func FormatProperty(key string) string {
	if identifierPattern.MatchString(key) {
		return "." + key
	}
	encoded, _ := json.Marshal(key)
	return "[" + string(encoded) + "]"
}

// FormatIndex formats a numeric key as `[index]` (DSH formatProperty on a
// non-string key).
func FormatIndex(index int) string { return "[" + itoa(index) + "]" }

// TrimSlash removes one trailing slash.
func TrimSlash(source string) string { return strings.TrimSuffix(source, "/") }

// Sanitize ensures a leading slash and no trailing slash.
func Sanitize(source string) string {
	if !strings.HasPrefix(source, "/") {
		source = "/" + source
	}
	return TrimSlash(source)
}
