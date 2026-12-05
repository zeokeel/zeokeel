// Go-only helper: JavaScript string semantics the DSH source relies on.

package planmode

import (
	"strings"
	"unicode"
)

// isJSWhitespace is ECMAScript WhiteSpace ∪ LineTerminator
// (`String.prototype.trim`).
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A || unicode.Is(unicode.Zs, r)
}

// trimJS is `String.prototype.trim`.
func trimJS(s string) string { return strings.TrimFunc(s, isJSWhitespace) }
