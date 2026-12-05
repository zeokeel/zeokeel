// Go-only file: the lossless JSON value model that DSH gets for free from
// JavaScript (`JSON.parse`, object spread, `JSON.stringify`) and from
// @deepseek-ai/dsh-util-values (`snapshotJsonValue`, `isJsonValue`,
// `deepEqualJson`). See PARITY.md "JSON value model".
//
// A Value is one of:
//
//	nil            JSON null
//	bool           JSON boolean
//	float64        JSON number (always float64, like a JS number)
//	string         JSON string
//	[]Value        JSON array
//	*Object        JSON object with JavaScript own-key order
//
// Undefined (the zero-size sentinel) models a JavaScript `undefined` member read
// and never appears inside a stored value.

package sessionformat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Value is one lossless JSON value (see the file comment for the admitted Go types).
type Value = any

type undefinedType struct{}

// Undefined is returned by Object.At for an absent member (JavaScript `undefined`).
var Undefined Value = undefinedType{}

// FromPlain converts a Go JSON value (as produced by a schemastery walk or a
// map-based projection) into the ordered model: plain maps become Objects whose
// members follow sorted key order, so a conversion never invents an order the
// source did not carry. A value already in the model is returned unchanged.
func FromPlain(v any) (Value, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case bool, string:
		return x, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, true
		}
		return normalizeNumber(x), true
	case float32:
		return FromPlain(float64(x))
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		parsed, err := x.Float64()
		if err != nil {
			return nil, false
		}
		return normalizeNumber(parsed), true
	case *Object:
		return x, true
	case []Value:
		out := make([]Value, len(x))
		for i, item := range x {
			converted, ok := FromPlain(item)
			if !ok {
				return nil, false
			}
			out[i] = converted
		}
		return out, true
	case map[string]any:
		out := NewObject()
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		for _, key := range SortedKeys(keys) {
			converted, ok := FromPlain(x[key])
			if !ok {
				return nil, false
			}
			out.Set(key, converted)
		}
		return out, true
	}
	// Anything else (a struct, a custom marshaler) still has a JSON form; take
	// it through the parser so a conversion never silently drops a member.
	encoded, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	parsed, err := ParseJSON(encoded)
	if err != nil {
		return nil, false
	}
	return parsed, true
}

// IsUndefined reports whether v is the Undefined sentinel.
func IsUndefined(v Value) bool {
	_, ok := v.(undefinedType)
	return ok
}

// Object is a JSON object whose key order follows JavaScript's own-property
// order: canonical array-index keys ascending first, then string keys in
// insertion order. Replacing an existing member keeps its position.
type Object struct {
	keys []string
	vals map[string]Value
}

// NewObject builds an object from alternating key/value arguments. A value of
// Undefined is skipped, mirroring `{ ...(x === undefined ? {} : { k: x }) }`.
// Go integers are normalized to float64.
func NewObject(kv ...any) *Object {
	if len(kv)%2 != 0 {
		panic("sessionformat.NewObject: odd argument count")
	}
	o := &Object{vals: make(map[string]Value, len(kv)/2)}
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			panic(fmt.Sprintf("sessionformat.NewObject: key %v is not a string", kv[i]))
		}
		if IsUndefined(kv[i+1]) {
			continue
		}
		o.Set(k, kv[i+1])
	}
	return o
}

// Len returns the number of own members.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Keys returns the own member names in JavaScript order (a fresh slice).
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string(nil), o.keys...)
}

// Has reports `Object.hasOwn(o, key)`.
func (o *Object) Has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.vals[key]
	return ok
}

// Get returns a member and whether it exists.
func (o *Object) Get(key string) (Value, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.vals[key]
	return v, ok
}

// At returns a member, or Undefined when it is absent (`o[key]`).
func (o *Object) At(key string) Value {
	if o == nil {
		return Undefined
	}
	v, ok := o.vals[key]
	if !ok {
		return Undefined
	}
	return v
}

// Set assigns a member in place. A new key takes its JavaScript position; an
// existing key keeps its position. Setting Undefined deletes the member (the
// member would vanish from JSON). Go integers are normalized to float64.
func (o *Object) Set(key string, v Value) {
	if IsUndefined(v) {
		o.Delete(key)
		return
	}
	v = normalizeNumber(v)
	if o.vals == nil {
		o.vals = map[string]Value{}
	}
	if _, ok := o.vals[key]; ok {
		o.vals[key] = v
		return
	}
	o.vals[key] = v
	if idx, ok := arrayIndexKey(key); ok {
		pos := 0
		for pos < len(o.keys) {
			other, isIndex := arrayIndexKey(o.keys[pos])
			if !isIndex || other > idx {
				break
			}
			pos++
		}
		o.keys = append(o.keys, "")
		copy(o.keys[pos+1:], o.keys[pos:])
		o.keys[pos] = key
		return
	}
	o.keys = append(o.keys, key)
}

// Delete removes a member (`delete o[key]`).
func (o *Object) Delete(key string) {
	if o == nil {
		return
	}
	if _, ok := o.vals[key]; !ok {
		return
	}
	delete(o.vals, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

// Clone returns a shallow copy (`{ ...o }`).
func (o *Object) Clone() *Object {
	c := &Object{keys: make([]string, 0, o.Len()), vals: make(map[string]Value, o.Len())}
	if o == nil {
		return c
	}
	c.keys = append(c.keys, o.keys...)
	for k, v := range o.vals {
		c.vals[k] = v
	}
	return c
}

// With returns a shallow copy with the given alternating key/value overrides
// (`{ ...o, k1: v1, k2: v2 }`). An Undefined override deletes the member.
func (o *Object) With(kv ...any) *Object {
	if len(kv)%2 != 0 {
		panic("sessionformat.Object.With: odd argument count")
	}
	c := o.Clone()
	for i := 0; i < len(kv); i += 2 {
		c.SetSpread(kv[i].(string), kv[i+1])
	}
	return c
}

// SetSpread assigns like an object-literal member: unlike Set, an Undefined
// value is retained as an explicit absent marker only in JavaScript; here it
// deletes, since JSON cannot hold it.
func (o *Object) SetSpread(key string, v Value) { o.Set(key, v) }

// Without returns a shallow copy without the named members (`const { a, ...rest } = o`).
func (o *Object) Without(keys ...string) *Object {
	c := o.Clone()
	for _, k := range keys {
		c.Delete(k)
	}
	return c
}

// Range calls fn for each member in order until fn returns false.
func (o *Object) Range(fn func(key string, v Value) bool) {
	if o == nil {
		return
	}
	for _, k := range o.keys {
		if !fn(k, o.vals[k]) {
			return
		}
	}
}

// MarshalJSON encodes the object with JSON.stringify semantics.
func (o *Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	if err := writeJS(&b, o, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// UnmarshalJSON decodes with JSON.parse semantics.
func (o *Object) UnmarshalJSON(data []byte) error {
	v, err := ParseJSON(data)
	if err != nil {
		return err
	}
	obj, ok := v.(*Object)
	if !ok {
		return errors.New("JSON value is not an object")
	}
	*o = *obj
	return nil
}

// arrayIndexKey reports whether key is a canonical array index (0..2^32-2).
func arrayIndexKey(key string) (uint64, bool) {
	if key == "" || len(key) > 10 {
		return 0, false
	}
	if len(key) > 1 && key[0] == '0' {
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

func normalizeNumber(v Value) Value {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	case float32:
		return float64(n)
	}
	return v
}

// Members returns an object's members for key lookups, accepting both shapes a
// config object can arrive in: an *Object (member order is not carried by the
// returned map) and a plain Go map. It reports false for any other value.
//
// Go-only: a host that receives a config value from somewhere that still uses
// Go maps reads it through the same helper as the ordered object, so widening a
// reader to ordered configs never changes the behavior of a value it already
// accepted.
func Members(v Value) (map[string]Value, bool) {
	switch x := v.(type) {
	case *Object:
		if x == nil {
			return nil, false
		}
		out := make(map[string]Value, x.Len())
		x.Range(func(key string, item Value) bool {
			out[key] = item
			return true
		})
		return out, true
	case map[string]any:
		return x, x != nil
	}
	return nil, false
}

// Arr builds a JSON array, normalizing Go integers to float64.
func Arr(items ...Value) []Value {
	out := make([]Value, len(items))
	for i, it := range items {
		out[i] = normalizeNumber(it)
	}
	return out
}

// AsObject returns v as an object (`isSessionFormatJsonObject`).
func AsObject(v Value) (*Object, bool) {
	o, ok := v.(*Object)
	return o, ok && o != nil
}

// AsArray returns v as an array.
func AsArray(v Value) ([]Value, bool) {
	a, ok := v.([]Value)
	return a, ok
}

// AsString returns v as a string.
func AsString(v Value) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// AsNumber returns v as a number.
func AsNumber(v Value) (float64, bool) {
	switch n := normalizeNumber(v).(type) {
	case float64:
		return n, true
	}
	return 0, false
}

// AsBool returns v as a boolean.
func AsBool(v Value) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

// StrictEqual reports JavaScript `a === b` for JSON scalars (objects and arrays
// compare by identity).
func StrictEqual(a, b Value) bool {
	a, b = normalizeNumber(a), normalizeNumber(b)
	switch x := a.(type) {
	case nil:
		return b == nil
	case undefinedType:
		return IsUndefined(b)
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case *Object:
		y, ok := b.(*Object)
		return ok && x == y
	case []Value:
		y, ok := b.([]Value)
		return ok && len(x) == len(y) && (len(x) == 0 && x == nil && y == nil || len(x) > 0 && &x[0] == &y[0])
	}
	return false
}

// TypeOf returns the JavaScript `typeof` of a JSON value.
func TypeOf(v Value) string {
	switch normalizeNumber(v).(type) {
	case undefinedType:
		return "undefined"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	}
	return "object"
}

// IsSafeInteger reports `Number.isSafeInteger(v)`.
func IsSafeInteger(v Value) bool {
	n, ok := AsNumber(v)
	return ok && !math.IsInf(n, 0) && !math.IsNaN(n) && n == math.Trunc(n) && math.Abs(n) <= 9007199254740991
}

// IsNegativeZero reports `Object.is(v, -0)`.
func IsNegativeZero(v Value) bool {
	n, ok := v.(float64)
	return ok && n == 0 && math.Signbit(n)
}

// IsJSONValue reports `isJsonValue(v)`: a finite, non-negative-zero JSON tree
// built only from the admitted Go types.
func IsJSONValue(v Value) bool {
	_, ok := cloneJSON(v, 0)
	return ok
}

// CloneJSON returns a detached deep copy (`snapshotJsonValue`), or false when v
// is not lossless JSON.
func CloneJSON(v Value) (Value, bool) { return cloneJSON(v, 0) }

func cloneJSON(v Value, depth int) (Value, bool) {
	if depth > 10000 {
		return nil, false
	}
	switch x := normalizeNumber(v).(type) {
	case nil:
		return nil, true
	case bool, string:
		return x, true
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) || (x == 0 && math.Signbit(x)) {
			return nil, false
		}
		return x, true
	case []Value:
		out := make([]Value, len(x))
		for i, it := range x {
			c, ok := cloneJSON(it, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = c
		}
		return out, true
	case *Object:
		if x == nil {
			return nil, false
		}
		out := &Object{keys: append([]string(nil), x.keys...), vals: make(map[string]Value, len(x.keys))}
		for _, k := range x.keys {
			c, ok := cloneJSON(x.vals[k], depth+1)
			if !ok {
				return nil, false
			}
			out.vals[k] = c
		}
		return out, true
	}
	return nil, false
}

// DeepEqual reports `deepEqualJson(a, b)` (object member order is ignored).
func DeepEqual(a, b Value) bool {
	a, b = normalizeNumber(a), normalizeNumber(b)
	switch x := a.(type) {
	case []Value:
		y, ok := b.([]Value)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !DeepEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case *Object:
		y, ok := b.(*Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for _, k := range x.keys {
			yv, ok := y.vals[k]
			if !ok || !DeepEqual(x.vals[k], yv) {
				return false
			}
		}
		return true
	}
	return StrictEqual(a, b)
}

// ParseJSON parses one JSON text with JSON.parse semantics: numbers become
// float64 (so `-0` is kept), duplicate keys keep the first position and the
// last value, and keys follow JavaScript own-property order.
func ParseJSON(data []byte) (Value, error) {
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

func parseValue(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return parseToken(dec, tok)
}

func parseToken(dec *json.Decoder, tok json.Token) (Value, error) {
	switch t := tok.(type) {
	case nil, bool, string:
		return t, nil
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil {
			var ne *strconv.NumError
			if errors.As(err, &ne) && ne.Err == strconv.ErrRange {
				return f, nil // ±Inf or 0, as JSON.parse would produce
			}
			return nil, err
		}
		return f, nil
	case json.Delim:
		switch t {
		case '[':
			out := []Value{}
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
			out := &Object{vals: map[string]Value{}}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errors.New("JSON object key is not a string")
				}
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				out.Set(k, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("unexpected JSON token %v", tok)
}

// Stringify returns `JSON.stringify(v)`. It returns "undefined"-free output:
// an Undefined argument yields the empty string.
func Stringify(v Value) string {
	var b bytes.Buffer
	if err := writeJS(&b, v, 0); err != nil {
		return ""
	}
	return b.String()
}

// MarshalJS encodes v exactly as JavaScript's `JSON.stringify(v)` would.
func MarshalJS(v Value) ([]byte, error) {
	var b bytes.Buffer
	if err := writeJS(&b, v, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// MarshalIndentJS encodes v exactly as JavaScript's
// `JSON.stringify(v, null, indent)` would: `indent` repeats once per nesting
// level, empty objects and arrays stay on one line, and members print in
// JavaScript own-key order. Go-only addition (PARITY.md): DSH reaches the same
// output through JSON.stringify's third argument.
func MarshalIndentJS(v Value, indent string) ([]byte, error) {
	var b bytes.Buffer
	if err := writeJSIndent(&b, v, 0, indent); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// StringifyIndent is MarshalIndentJS's string form.
func StringifyIndent(v Value, indent string) string {
	out, err := MarshalIndentJS(v, indent)
	if err != nil {
		return ""
	}
	return string(out)
}

// writeJSIndent is writeJS with JSON.stringify's gap argument.
func writeJSIndent(b *bytes.Buffer, v Value, depth int, gap string) error {
	if depth > maxJSONDepth {
		return ErrDeepJSON
	}
	newline := func(level int) {
		if gap == "" {
			return
		}
		b.WriteByte('\n')
		for range level {
			b.WriteString(gap)
		}
	}
	switch x := normalizeNumber(v).(type) {
	case []Value:
		members := make([]Value, 0, len(x))
		for _, it := range x {
			if IsUndefined(it) {
				it = nil
			}
			members = append(members, it)
		}
		if len(members) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteByte('[')
		for i, it := range members {
			if i > 0 {
				b.WriteByte(',')
			}
			newline(depth + 1)
			if err := writeJSIndent(b, it, depth+1, gap); err != nil {
				return err
			}
		}
		newline(depth)
		b.WriteByte(']')
		return nil
	case *Object:
		if x == nil {
			b.WriteString("null")
			return nil
		}
		keys := make([]string, 0, len(x.keys))
		for _, k := range x.keys {
			if !IsUndefined(x.vals[k]) {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			newline(depth + 1)
			writeJSString(b, k)
			b.WriteByte(':')
			if gap != "" {
				b.WriteByte(' ')
			}
			if err := writeJSIndent(b, x.vals[k], depth+1, gap); err != nil {
				return err
			}
		}
		newline(depth)
		b.WriteByte('}')
		return nil
	}
	return writeJS(b, v, depth)
}

// maxJSONDepth bounds value recursion. DSH's JSON.stringify throws a
// TypeError on a circular structure; Go would otherwise recurse until the
// goroutine stack overflows, which is fatal and unrecoverable. The bound
// matches the clone/snapshot depth cap.
const maxJSONDepth = 10000

// ErrDeepJSON is returned when a value is cyclic or nested past the depth
// bound.
var ErrDeepJSON = errors.New("JSON value is cyclic or too deeply nested")

func writeJS(b *bytes.Buffer, v Value, depth int) error {
	if depth > maxJSONDepth {
		return ErrDeepJSON
	}
	switch x := normalizeNumber(v).(type) {
	case nil:
		b.WriteString("null")
	case undefinedType:
		return nil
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
	case []Value:
		b.WriteByte('[')
		for i, it := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if IsUndefined(it) {
				b.WriteString("null")
				continue
			}
			if err := writeJS(b, it, depth+1); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case *Object:
		if x == nil {
			b.WriteString("null")
			return nil
		}
		b.WriteByte('{')
		first := true
		for _, k := range x.keys {
			it := x.vals[k]
			if IsUndefined(it) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			writeJSString(b, k)
			b.WriteByte(':')
			if err := writeJS(b, it, depth+1); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("unsupported JSON value type %T", v)
	}
	return nil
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
		// Go: 1e+21, 1.5e-07; JS: 1e+21, 1.5e-7.
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[0]
		digits := strings.TrimLeft(exp[1:], "0")
		if digits == "" {
			digits = "0"
		}
		return mant + "e" + string(sign) + digits
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

const hexDigits = "0123456789abcdef"

func writeJSString(b *bytes.Buffer, s string) {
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
			b.WriteString(`�`)
			i++
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	b.WriteByte('"')
}

// SortedKeys returns keys sorted by UTF-16 code units (JavaScript default sort).
func SortedKeys(keys []string) []string {
	out := append([]string(nil), keys...)
	sort.Slice(out, func(i, j int) bool { return CompareUTF16(out[i], out[j]) < 0 })
	return out
}

// CompareUTF16 compares two strings by UTF-16 code units (JavaScript `<`).
func CompareUTF16(a, b string) int {
	ua, ub := utf16Units(a), utf16Units(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			if ua[i] < ub[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(ua) < len(ub):
		return -1
	case len(ua) > len(ub):
		return 1
	}
	return 0
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
			continue
		}
		out = append(out, uint16(r))
	}
	return out
}

// UTF16Length returns the JavaScript `.length` of s.
func UTF16Length(s string) int { return len(utf16Units(s)) }
