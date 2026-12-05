// Go-only helper (no DSH file): `JSON.stringify` with JavaScript's exact
// output — insertion-ordered objects, no HTML escaping, U+2028/U+2029 left
// raw, JS number formatting — so graph revisions (sha1 over the stringified
// graph) and source-map bodies are byte-identical to DSH's.

package modules

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// jsField is one ordered object member.
type jsField struct {
	Key   string
	Value any
}

// jsObject is an insertion-ordered JavaScript object.
type jsObject []jsField

// get returns a member's value.
func (o jsObject) get(key string) (any, bool) {
	for _, f := range o {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// jsValuer is implemented by wire types with a fixed key order.
type jsValuer interface{ jsValue() jsObject }

// MarshalJSON encodes the object in insertion order without HTML escaping, the
// way `JSON.stringify` does (Go-only: lets a jsObject stand in for a plain
// JavaScript object in any marshalled value).
func (o jsObject) MarshalJSON() ([]byte, error) { return []byte(jsonStringify(o)), nil }

// sortedKeys lists a map's keys in sorted order (Go maps have none, and a
// published object needs a deterministic one).
func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringsToAny(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

// jsonStringify renders value as JavaScript's JSON.stringify would.
func jsonStringify(value any) string {
	var b strings.Builder
	writeJS(&b, value)
	return b.String()
}

func writeJS(b *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeJSString(b, v)
	case int:
		b.WriteString(strconv.Itoa(v))
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case float64:
		b.WriteString(jsNumber(v))
	case json.Number:
		if f, err := v.Float64(); err == nil {
			b.WriteString(jsNumber(f))
		} else {
			b.WriteString(v.String())
		}
	case jsObject:
		b.WriteByte('{')
		for i, f := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSString(b, f.Key)
			b.WriteByte(':')
			writeJS(b, f.Value)
		}
		b.WriteByte('}')
	case jsValuer:
		writeJS(b, v.jsValue())
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		o := make(jsObject, len(keys))
		for i, k := range keys {
			o[i] = jsField{k, v[k]}
		}
		writeJS(b, o)
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJS(b, item)
		}
		b.WriteByte(']')
	case []string:
		writeJS(b, stringsToAny(v))
	default:
		data, err := json.Marshal(v)
		if err != nil {
			b.WriteString("null")
			return
		}
		decoded, err := decodeJSON(data)
		if err != nil {
			b.WriteString("null")
			return
		}
		writeJS(b, decoded)
	}
}

// jsNumber formats a float64 as JavaScript's Number#toString.
func jsNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if i := strings.IndexByte(s, 'e'); i >= 0 {
		mant, exp := s[:i], s[i+1:]
		sign := "+"
		if exp[0] == '-' || exp[0] == '+' {
			if exp[0] == '-' {
				sign = "-"
			}
			exp = exp[1:]
		}
		exp = strings.TrimLeft(exp, "0")
		return mant + "e" + sign + exp
	}
	return s
}

const hexDigits = "0123456789abcdef"

func writeJSString(b *strings.Builder, s string) {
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
				b.WriteByte(hexDigits[r>>4])
				b.WriteByte(hexDigits[r&0xf])
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// parseOrderedJSON decodes JSON keeping object member order (JSON.parse's
// insertion order); objects become jsObject and numbers json.Number.
func parseOrderedJSON(data []byte) (any, error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	value, err := readOrdered(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err == nil {
		return nil, &json.SyntaxError{Offset: dec.InputOffset()}
	}
	return value, nil
}

func readOrdered(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := jsObject{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyTok.(string)
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				replaced := false
				for i := range o {
					if o[i].Key == key {
						o[i].Value = value
						replaced = true
					}
				}
				if !replaced {
					o = append(o, jsField{key, value})
				}
			}
			_, err := dec.Token()
			return o, err
		case '[':
			list := []any{}
			for dec.More() {
				value, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, value)
			}
			_, err := dec.Token()
			return list, err
		}
	}
	return tok, nil
}
