// Schema.prototype.toString formatters of DSH vendor/schemastery and the
// JavaScript value coercions its error messages use (`${data}`,
// JSON.stringify).

package schemastery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// String formats the schema as a compact TypeScript-like type
// (`toString()`).
func (s *Schema) String() string { return s.format(false) }

// Format is `toString(inline)`.
func (s *Schema) Format(inline bool) string { return s.format(inline) }

func (s *Schema) format(inline bool) string {
	switch s.Type {
	case "is":
		return s.Constructor
	case "any", "never", "string", "number", "boolean", "bitset", "function":
		return s.Type
	case "const":
		if text, ok := s.Value.(string); ok {
			return jsonStringify(text)
		}
		return jsString(s.Value)
	case "array":
		return s.Inner.format(true) + "[]"
	case "dict":
		return fmt.Sprintf("{ [key: %s]: %s }", s.SKey.String(), s.Inner.String())
	case "tuple":
		parts := make([]string, len(s.List))
		for i, inner := range s.List {
			parts[i] = inner.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case "object":
		if len(s.DictKeys) == 0 {
			return "{}"
		}
		parts := make([]string, len(s.DictKeys))
		for i, key := range s.DictKeys {
			inner := s.Dict[key]
			optional := "?"
			if inner.meta.Required() {
				optional = ""
			}
			parts[i] = key + optional + ": " + inner.String()
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	case "union":
		parts := make([]string, len(s.List))
		for i, inner := range s.List {
			parts[i] = inner.String()
		}
		result := strings.Join(parts, " | ")
		if inline {
			return "(" + result + ")"
		}
		return result
	case "intersect":
		parts := make([]string, len(s.List))
		for i, inner := range s.List {
			parts[i] = inner.format(true)
		}
		return strings.Join(parts, " & ")
	case "transform":
		return s.Inner.format(inline)
	}
	return "Schema<" + s.Type + ">"
}

func isFunc(value any) bool {
	return value != nil && reflect.TypeOf(value).Kind() == reflect.Func
}

// jsTypeof is JavaScript `typeof` over Go values.
func jsTypeof(value any) string {
	switch value.(type) {
	case nil:
		return "undefined"
	case string:
		return "string"
	case bool:
		return "boolean"
	}
	if _, ok := cosmokit.ToNumber(value); ok {
		return "number"
	}
	if isFunc(value) {
		return "function"
	}
	return "object"
}

// jsStrictEqual is `===` over Go values (numbers compare across types).
func jsStrictEqual(a, b any) bool {
	if na, ok := cosmokit.ToNumber(a); ok {
		nb, ok := cosmokit.ToNumber(b)
		return ok && na == nb
	}
	defer func() { _ = recover() }()
	return a == b
}

// jsString is the template-literal coercion `${value}`.
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "undefined"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			if item != nil {
				parts[i] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	case time.Time:
		return v.Format("Mon Jan 02 2006 15:04:05 GMT-0700")
	case *regexp.Regexp:
		return "/" + v.String() + "/"
	case *url.URL:
		return v.String()
	case []byte:
		return "[object ArrayBuffer]"
	case error:
		return "Error: " + v.Error()
	}
	if n, ok := cosmokit.ToNumber(value); ok {
		return cosmokit.NumberToString(n)
	}
	if isFunc(value) {
		return "function () { [native code] }"
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		parts := make([]string, rv.Len())
		for i := range parts {
			parts[i] = jsString(rv.Index(i).Interface())
		}
		return strings.Join(parts, ",")
	}
	if s, ok := value.(fmt.Stringer); ok && rv.Kind() != reflect.Map && rv.Kind() != reflect.Struct {
		return s.String()
	}
	return "[object Object]"
}

// jsonStringify is JSON.stringify: a top-level nil is `undefined`.
func jsonStringify(value any) string {
	if value == nil {
		return "undefined"
	}
	var buf bytes.Buffer
	writeJSONValue(&buf, value)
	return buf.String()
}

// writeJSONValue writes value as JSON.stringify does: sorted object keys
// (Go maps carry no insertion order), JavaScript number formatting, no HTML
// escaping, and non-finite numbers as null.
func writeJSONValue(buf *bytes.Buffer, value any) { writeJSONWith(buf, value, nil) }

// writeJSONWith writes value; a nested *Schema is written as its uid when ser
// is the serialisation in progress, or as a standalone toJSON() otherwise.
func writeJSONWith(buf *bytes.Buffer, value any, ser *serializer) {
	switch v := value.(type) {
	case nil:
		buf.WriteString("null")
	case string:
		writeJSONString(buf, v)
	case bool:
		if v {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.RawMessage:
		buf.Write(v)
	case *Schema:
		if ser != nil {
			buf.WriteString(cosmokit.NumberToString(float64(ser.ref(v))))
		} else {
			v.writeJSON(buf)
		}
	case *cosmokit.Volatile:
		buf.WriteString("{}")
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if item == nil || isFunc(item) {
				buf.WriteString("null")
			} else {
				writeJSONWith(buf, item, ser)
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		first := true
		for _, key := range keys {
			item := v[key]
			if isFunc(item) || item == undefined {
				continue
			}
			if !first {
				buf.WriteByte(',')
			}
			first = false
			writeJSONString(buf, key)
			buf.WriteByte(':')
			writeJSONWith(buf, item, ser)
		}
		buf.WriteByte('}')
	default:
		if n, ok := cosmokit.ToNumber(value); ok {
			if math.IsInf(n, 0) || math.IsNaN(n) {
				buf.WriteString("null")
			} else {
				buf.WriteString(cosmokit.NumberToString(n))
			}
			return
		}
		encoder := json.NewEncoder(buf)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			buf.WriteString("null")
			return
		}
		buf.Truncate(buf.Len() - 1) // Encode appends a newline
	}
}

func writeJSONString(buf *bytes.Buffer, text string) {
	buf.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}
