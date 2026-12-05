// Go-only helper (no DSH file): JavaScript JSON value semantics.
//
// pi-ai and DSH serialize plain objects with JSON.stringify, whose key order
// is the object's own-property order (array-index keys ascending, then
// insertion order) and whose escaping and number formatting differ from
// encoding/json. Tool-call arguments are re-stringified this way, and the
// prefix digest hashes JSON.stringify output, so both need it byte for byte.

package llmpiai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// jsObject is a JSON object with JavaScript own-property order.
type jsObject struct {
	keys   []string
	values map[string]any
}

func newJSObject() *jsObject { return &jsObject{values: map[string]any{}} }

// isArrayIndex reports whether key is a canonical array index (JS orders
// these first, ascending).
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < '0' || key[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(key, 10, 64)
	return err == nil && n < math.MaxUint32
}

// set assigns key, keeping the first insertion position.
func (o *jsObject) set(key string, value any) *jsObject {
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
	return o
}

func (o *jsObject) get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.values[key]
	return v, ok
}

func (o *jsObject) delete(key string) {
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

// ordered returns the keys in JS own-property order.
func (o *jsObject) ordered() []string {
	if o == nil {
		return nil
	}
	var indices, names []string
	for _, k := range o.keys {
		if isArrayIndex(k) {
			indices = append(indices, k)
		} else {
			names = append(names, k)
		}
	}
	sort.SliceStable(indices, func(i, j int) bool {
		a, _ := strconv.ParseUint(indices[i], 10, 64)
		b, _ := strconv.ParseUint(indices[j], 10, 64)
		return a < b
	})
	return append(indices, names...)
}

func (o *jsObject) len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// clone deep-copies a JSON value.
func jsClone(value any) any {
	switch v := value.(type) {
	case *jsObject:
		out := newJSObject()
		for _, k := range v.keys {
			out.set(k, jsClone(v.values[k]))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = jsClone(e)
		}
		return out
	default:
		return v
	}
}

// jsParse parses JSON text into nil, bool, float64, string, []any and
// *jsObject (duplicate keys keep the first position and the last value, as
// JSON.parse does).
func jsParse(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := jsParseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err == nil {
		return nil, fmt.Errorf("unexpected trailing JSON content")
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected trailing JSON content")
	}
	return value, nil
}

func jsParseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := newJSObject()
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyTok.(string)
				value, err := jsParseValue(dec)
				if err != nil {
					return nil, err
				}
				obj.set(key, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				value, err := jsParseValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("unexpected delimiter %v", t)
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil && !strings.Contains(err.Error(), "range") {
			return nil, err
		}
		return f, nil
	default:
		return t, nil
	}
}

// jsStringify is JSON.stringify for values built from nil, bool, numbers,
// strings, []any, *jsObject, map[string]any (sorted keys), json.RawMessage
// (re-read in JS order) and []string.
func jsStringify(value any) string {
	var b strings.Builder
	jsWrite(&b, value)
	return b.String()
}

func jsWrite(b *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		b.WriteString(jsNumber(v))
	case int:
		b.WriteString(strconv.Itoa(v))
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case string:
		jsQuote(b, v)
	case []string:
		b.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			jsQuote(b, e)
		}
		b.WriteByte(']')
	case []any:
		b.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if e == nil || isUndefined(e) {
				b.WriteString("null")
				continue
			}
			jsWrite(b, e)
		}
		b.WriteByte(']')
	case *jsObject:
		b.WriteByte('{')
		first := true
		for _, k := range v.ordered() {
			member := v.values[k]
			if isUndefined(member) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			jsQuote(b, k)
			b.WriteByte(':')
			jsWrite(b, member)
		}
		b.WriteByte('}')
	case map[string]any:
		obj := newJSObject()
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			obj.set(k, v[k])
		}
		jsWrite(b, obj)
	case json.RawMessage:
		parsed, err := jsParse(v)
		if err != nil {
			b.WriteString("null")
			return
		}
		jsWrite(b, parsed)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			b.WriteString("null")
			return
		}
		jsWrite(b, json.RawMessage(raw))
	}
}

// jsStringifyIndent is JSON.stringify(value, null, 2): the same members in the
// same order, with every nested level indented two spaces.
func jsStringifyIndent(value any) string {
	var b strings.Builder
	jsWriteIndent(&b, value, "")
	return b.String()
}

func jsWriteIndent(b *strings.Builder, value any, indent string) {
	inner := indent + "  "
	switch v := value.(type) {
	case *jsObject:
		if len(v.ordered()) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		first := true
		for _, k := range v.ordered() {
			member := v.values[k]
			if isUndefined(member) {
				continue
			}
			if !first {
				b.WriteString(",\n")
			}
			first = false
			b.WriteString(inner)
			jsQuote(b, k)
			b.WriteString(": ")
			jsWriteIndent(b, member, inner)
		}
		b.WriteString("\n")
		b.WriteString(indent)
		b.WriteByte('}')
	case []any:
		if len(v) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range v {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			if e == nil || isUndefined(e) {
				b.WriteString("null")
				continue
			}
			jsWriteIndent(b, e, inner)
		}
		b.WriteString("\n")
		b.WriteString(indent)
		b.WriteByte(']')
	case json.RawMessage:
		parsed, err := jsParse(v)
		if err != nil {
			b.WriteString("null")
			return
		}
		jsWriteIndent(b, parsed, indent)
	case map[string]any:
		obj := newJSObject()
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			obj.set(k, v[k])
		}
		jsWriteIndent(b, obj, indent)
	default:
		// Scalars (and anything else) stringify exactly as the compact form.
		jsWrite(b, value)
	}
}

// undefinedValue marks an absent member (JSON.stringify omits it).
type undefinedValue struct{}

func isUndefined(value any) bool { _, ok := value.(undefinedValue); return ok }

// jsNumber formats a float64 as JavaScript Number.prototype.toString does.
func jsNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	if f == 0 {
		return "0"
	}
	abs := math.Abs(f)
	if abs >= 1e21 || abs < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mantissa, exp, _ := strings.Cut(s, "e")
		if exp[0] == '+' {
			exp = exp[1:]
			return mantissa + "e+" + strings.TrimLeft(exp, "0")
		}
		return mantissa + "e-" + strings.TrimLeft(exp[1:], "0")
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// jsQuote writes a JSON.stringify string literal (well-formed stringify:
// lone surrogates cannot occur in Go strings; invalid UTF-8 becomes U+FFFD).
func jsQuote(b *strings.Builder, s string) {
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
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// jsTruthyString returns s when the value is a non-empty string.
func jsString(value any) (string, bool) {
	s, ok := value.(string)
	return s, ok
}

// jsObjectOf reports whether value is a plain (non-array) object.
func jsObjectOf(value any) (*jsObject, bool) {
	o, ok := value.(*jsObject)
	return o, ok && o != nil
}

// jsRaw re-encodes a value as compact JS JSON bytes.
func jsRaw(value any) json.RawMessage { return json.RawMessage(jsStringify(value)) }
