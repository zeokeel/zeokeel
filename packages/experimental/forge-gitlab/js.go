// Go-only (no DSH file): the JavaScript value semantics this port relies on.
//
// DSH runs on JS, so its observable text and numbers come from `JSON.parse`,
// `JSON.stringify`, `Date.parse`, `String.prototype.trim`,
// `encodeURIComponent`, `String.prototype.toLowerCase`, string comparison by
// UTF-16 code unit, and `Buffer.byteLength`. The Go standard library differs in
// each of those corners, so they are reproduced here.

package forgegitlab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// jsParseJSON is `JSON.parse`: the decoded value, or false when the text is
// not JSON. Numbers decode as float64, as in JS.
func jsParseJSON(text string) (any, bool) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return nil, false
	}
	return value, true
}

// jsJSONBytes is `Buffer.byteLength(JSON.stringify(value))`. Key order does not
// change the length, so Go's sorted object keys are fine; HTML characters stay
// unescaped, as `JSON.stringify` leaves them.
func jsJSONBytes(value any) int {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return 0
	}
	// Encode terminates every value with a newline.
	return buffer.Len() - 1
}

// jsDateParse is `Date.parse`: milliseconds since the epoch, or false for a
// time it does not accept (JS `NaN`). GitLab reports ISO 8601 times with an
// offset; a time without one reads as UTC here.
func jsDateParse(text string) (float64, bool) {
	trimmed := jsTrimSpace(text)
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02",
	} {
		parsed, err := time.Parse(layout, trimmed)
		if err != nil {
			continue
		}
		return float64(parsed.UnixMilli()), true
	}
	return 0, false
}

// jsTrimSpace is `String.prototype.trim`: the ECMAScript whitespace set.
func jsTrimSpace(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// jsLower is `String.prototype.toLowerCase` for the ASCII host and path
// characters the provider contract allows.
func jsLower(value string) string {
	changed := false
	for i := 0; i < len(value); i++ {
		if value[i] >= 'A' && value[i] <= 'Z' {
			changed = true
			break
		}
	}
	if !changed {
		return value
	}
	out := []byte(value)
	for i := range out {
		if out[i] >= 'A' && out[i] <= 'Z' {
			out[i] += 'a' - 'A'
		}
	}
	return string(out)
}

// jsEncodeURIComponent is `encodeURIComponent`: the unreserved set stays, and
// every other UTF-8 byte becomes an uppercase percent escape.
func jsEncodeURIComponent(value string) string {
	const hex = "0123456789ABCDEF"
	var builder strings.Builder
	builder.Grow(len(value))
	for i := 0; i < len(value); i++ {
		character := value[i]
		switch {
		case character >= 'A' && character <= 'Z', character >= 'a' && character <= 'z', character >= '0' && character <= '9',
			character == '-', character == '_', character == '.', character == '!', character == '~',
			character == '*', character == '\'', character == '(', character == ')':
			builder.WriteByte(character)
		default:
			builder.WriteByte('%')
			builder.WriteByte(hex[character>>4])
			builder.WriteByte(hex[character&0x0f])
		}
	}
	return builder.String()
}

// jsQuote is `JSON.stringify` for one string, as provider messages embed
// project paths and commit names.
func jsQuote(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, character := range value {
		switch character {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if character < 0x20 {
				builder.WriteString(fmt.Sprintf(`\u%04x`, character))
				continue
			}
			builder.WriteRune(character)
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

// jsCompareUTF16 orders two strings by UTF-16 code unit, as `<` does.
func jsCompareUTF16(left, right string) int {
	leftUnits := utf16.Encode([]rune(left))
	rightUnits := utf16.Encode([]rune(right))
	for index := 0; index < len(leftUnits) && index < len(rightUnits); index++ {
		if leftUnits[index] != rightUnits[index] {
			if leftUnits[index] < rightUnits[index] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(leftUnits) < len(rightUnits):
		return -1
	case len(leftUnits) > len(rightUnits):
		return 1
	}
	return 0
}

// jsLastIndex is `Array.prototype.findLast` over two-word records: the last
// entry whose first word is name.
func jsFindLastValue(values [][2]string, name string) (string, bool) {
	for index := len(values) - 1; index >= 0; index-- {
		if values[index][0] == name {
			return values[index][1], true
		}
	}
	return "", false
}

// jsInt is `Number(text)` for a string of digits, as `String(ref.number)` and
// query variables use.
func jsInt(value int) string { return strconv.Itoa(value) }
