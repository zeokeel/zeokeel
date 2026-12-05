// JavaScript string-length parity for Inspector protocol limits.
//
// DSH measures every protocol string with `.length`, which counts UTF-16 code
// units rather than Unicode scalar values. Go's len counts bytes, so all
// length-bounded protocol checks go through UTF16Length (HANDOFF deviation
// class 4).

package inspector

import "unicode/utf16"

// UTF16Length is JavaScript's `value.length`.
func UTF16Length(value string) int {
	for index := 0; index < len(value); index++ {
		if value[index] >= 0x80 {
			return len(utf16.Encode([]rune(value)))
		}
	}
	return len(value)
}

// sortStrings sorts in place (a tiny helper so callers need no import).
func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for cursor := index; cursor > 0 && values[cursor] < values[cursor-1]; cursor-- {
			values[cursor], values[cursor-1] = values[cursor-1], values[cursor]
		}
	}
}

// sortedKeys returns a map's keys in ascending order.
func sortedKeys[Value any](values map[string]Value) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sortStrings(keys)
	return keys
}
