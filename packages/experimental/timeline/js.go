// Go-only helper: JavaScript value semantics the DSH Timeline source relies on
// (String.prototype.trim, UTF-16 lengths, Math.round, Date#toISOString,
// JSON.stringify and optional members).

package timeline

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// isJSWhitespace is ECMAScript WhiteSpace ∪ LineTerminator.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A || unicode.Is(unicode.Zs, r)
}

// trimJS is `String.prototype.trim`.
func trimJS(s string) string { return strings.TrimFunc(s, isJSWhitespace) }

// jsLen is the JavaScript `.length` of s (UTF-16 code units).
func jsLen(s string) int { return sf.UTF16Length(s) }

// jsSlice is `s.slice(0, n)` in UTF-16 code units.
func jsSlice(s string, n int) string {
	units := utf16.Encode([]rune(s))
	if n >= len(units) {
		return s
	}
	if n < 0 {
		n = 0
	}
	return string(utf16.Decode(units[:n]))
}

// jsRound is `Math.round`.
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

// isoString is `new Date(ms).toISOString()`.
func isoString(ms float64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")
}

// stringify is `JSON.stringify(value)` for a Go value marshalled in field
// order (HTML characters are not escaped, as in JavaScript).
func stringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// stringifyIndent is `JSON.stringify(value, null, 2)`.
func stringifyIndent(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// toJSONValue is `JSON.parse(JSON.stringify(value))` as an ordered value.
func toJSONValue(value any) (sf.Value, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return sf.ParseJSON(buffer.Bytes())
}

// Maybe is an optional member: Set false is an absent key (`undefined`).
// Marshal with `omitzero`.
type Maybe[T any] struct {
	Set bool
	V   T
}

// Some is a present optional member.
func Some[T any](value T) Maybe[T] { return Maybe[T]{Set: true, V: value} }

// IsZero reports an absent member for `omitzero`.
func (m Maybe[T]) IsZero() bool { return !m.Set }

// MarshalJSON writes the present value.
func (m Maybe[T]) MarshalJSON() ([]byte, error) { return json.Marshal(m.V) }

// UnmarshalJSON marks the member present.
func (m *Maybe[T]) UnmarshalJSON(data []byte) error {
	m.Set = true
	return json.Unmarshal(data, &m.V)
}

// Ref is a nullable identifier or enum value; "" is JSON null.
type Ref string

// MarshalJSON writes null for the empty reference.
func (r Ref) MarshalJSON() ([]byte, error) {
	if r == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(r))
}

// UnmarshalJSON reads null as the empty reference.
func (r *Ref) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*r = ""
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	*r = Ref(text)
	return nil
}

func ptr[T any](value T) *T { return &value }

func maxOf(first float64, rest ...float64) float64 {
	result := first
	for _, value := range rest {
		result = math.Max(result, value)
	}
	return result
}
