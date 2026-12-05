// Go-only file: the JavaScript JSON value model the JSON backend needs for
// byte compatibility with DSH. DSH stores opaque JS values and writes them
// with `JSON.stringify(document, null, 2)`; Go's encoding/json differs in
// key order (maps sort), string escaping (HTML characters, U+2028/2029) and
// number rendering. Every stored value is therefore normalized through this
// model: JSON.parse semantics on input (numbers are float64, duplicate keys
// keep the first position and the last value, canonical array-index keys
// order first ascending, then insertion order) and JSON.stringify semantics
// on output.
//
// A JS value is nil, bool, float64, string, []any or *Object.

package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Object is a JSON object in JavaScript own-property order.
type Object struct {
	keys []string
	vals map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object { return &Object{vals: map[string]any{}} }

// Keys returns the own keys in JavaScript order.
func (o *Object) Keys() []string { return append([]string(nil), o.keys...) }

// Len is the number of own members.
func (o *Object) Len() int { return len(o.keys) }

// Get returns one member.
func (o *Object) Get(key string) (any, bool) {
	v, ok := o.vals[key]
	return v, ok
}

// Set adds or replaces a member; a replaced member keeps its position, a
// new canonical array-index key is placed among the index keys ascending.
func (o *Object) Set(key string, value any) {
	if _, ok := o.vals[key]; ok {
		o.vals[key] = value
		return
	}
	o.vals[key] = value
	index, isIndex := arrayIndexKey(key)
	if !isIndex {
		o.keys = append(o.keys, key)
		return
	}
	at := len(o.keys)
	for i, existing := range o.keys {
		other, otherIndex := arrayIndexKey(existing)
		if !otherIndex || other > index {
			at = i
			break
		}
	}
	o.keys = append(o.keys, "")
	copy(o.keys[at+1:], o.keys[at:])
	o.keys[at] = key
}

// arrayIndexKey reports whether key is a canonical array index (0..2^32-2).
func arrayIndexKey(key string) (uint64, bool) {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
	}
	if n > math.MaxUint32-1 {
		return 0, false
	}
	return n, true
}

// OrderEntries returns entries in the order `Object.fromEntries` would
// enumerate them (later duplicates replace earlier values in place).
func OrderEntries(entries []Entry) []Entry {
	object := NewObject()
	for _, entry := range entries {
		object.Set(entry.Key, entry.Value)
	}
	out := make([]Entry, 0, object.Len())
	for _, key := range object.keys {
		out = append(out, Entry{Key: key, Value: object.vals[key].(json.RawMessage)})
	}
	return out
}

// ParseJSON parses one JSON text with JSON.parse semantics.
func ParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, errors.New("unexpected non-whitespace character after JSON")
		}
		return nil, err
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case nil, bool, string:
		return t, nil
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil {
			var numErr *strconv.NumError
			if errors.As(err, &numErr) && numErr.Err == strconv.ErrRange {
				return f, nil
			}
			return nil, err
		}
		return f, nil
	case json.Delim:
		switch t {
		case '[':
			out := []any{}
			for dec.More() {
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return out, nil
		case '{':
			out := NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := kt.(string)
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				out.Set(key, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("unexpected JSON token %v", tok)
}

// ToJSValue converts a Go value into the JS value model: JS values pass
// through, json.RawMessage is parsed, anything else is marshaled with
// encoding/json first (a marshal error is returned, like a throwing
// `toJSON`).
func ToJSValue(value any) (any, error) {
	switch v := value.(type) {
	case nil, bool, float64, string, *Object:
		return v, nil
	case json.RawMessage:
		if v == nil {
			return nil, nil
		}
		return ParseJSON(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			converted, err := ToJSValue(item)
			if err != nil {
				return nil, err
			}
			out[i] = converted
		}
		return out, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return ParseJSON(encoded)
}

// Normalize returns value as compact JSON.stringify output.
func Normalize(value any) (json.RawMessage, error) {
	js, err := ToJSValue(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(Stringify(js, "")), nil
}

// Stringify renders a JS value exactly like `JSON.stringify(value, null,
// indent)` (indent "" is compact).
func Stringify(value any, indent string) string {
	var b strings.Builder
	writeJS(&b, value, indent, "")
	return b.String()
}

func writeJS(b *strings.Builder, value any, indent, current string) {
	switch x := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		b.WriteString(FormatNumber(x))
	case string:
		writeJSString(b, x)
	case json.RawMessage:
		parsed, err := ParseJSON(x)
		if err != nil {
			b.WriteString("null")
			return
		}
		writeJS(b, parsed, indent, current)
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		inner := current + indent
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString("\n" + inner)
			}
			writeJS(b, item, indent, inner)
		}
		if indent != "" {
			b.WriteString("\n" + current)
		}
		b.WriteByte(']')
	case *Object:
		if x == nil {
			b.WriteString("null")
			return
		}
		if len(x.keys) == 0 {
			b.WriteString("{}")
			return
		}
		inner := current + indent
		b.WriteByte('{')
		for i, key := range x.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString("\n" + inner)
			}
			writeJSString(b, key)
			b.WriteByte(':')
			if indent != "" {
				b.WriteByte(' ')
			}
			writeJS(b, x.vals[key], indent, inner)
		}
		if indent != "" {
			b.WriteString("\n" + current)
		}
		b.WriteByte('}')
	default:
		converted, err := ToJSValue(value)
		if err != nil {
			b.WriteString("null")
			return
		}
		writeJS(b, converted, indent, current)
	}
}

// FormatNumber renders a number like JavaScript `String(n)` inside JSON
// (non-finite values become `null`, `-0` becomes `0`).
func FormatNumber(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "null"
	}
	if f == 0 {
		return "0"
	}
	abs := math.Abs(f)
	if abs >= 1e21 || abs < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mant, exp, _ := strings.Cut(s, "e")
		digits := strings.TrimLeft(exp[1:], "0")
		if digits == "" {
			digits = "0"
		}
		return mant + "e" + exp[:1] + digits
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

const hexDigits = "0123456789abcdef"

func writeJSString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch c {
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
				if c < 0x20 {
					b.WriteString(`\u00`)
					b.WriteByte(hexDigits[c>>4])
					b.WriteByte(hexDigits[c&0xf])
				} else {
					b.WriteByte(c)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteString("�")
			i++
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	b.WriteByte('"')
}
