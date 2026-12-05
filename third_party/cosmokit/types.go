// Port of DSH vendor/cosmokit/src/types.ts: clone, deepEqual and the Binary
// codecs, over Go's JSON-shaped values (nil, bool, numbers, string, []any,
// map[string]any, and the ordered *sessionformat.Object a config object is)
// plus the opaque values DSH special-cases (time.Time, *regexp.Regexp, []byte,
// *url.URL, *Volatile).

package cosmokit

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ToNumber converts any Go numeric value (and json.Number) to the float64 of
// the JavaScript number model; ok is false for non-numbers.
func ToNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

// Clone deep-copies a value: objects and arrays are copied recursively
// (cycles preserved), []byte and time.Time are copied, *regexp.Regexp is
// recompiled, and every other value is shared.
func Clone[T any](source T) T {
	result, _ := cloneValue(any(source), map[uintptr]any{}).(T)
	return result
}

func cloneValue(source any, refs map[uintptr]any) any {
	switch v := source.(type) {
	case nil:
		return nil
	case map[string]any:
		if v == nil {
			return v
		}
		key := reflect.ValueOf(v).Pointer()
		if cached, ok := refs[key]; ok {
			return cached
		}
		result := make(map[string]any, len(v))
		refs[key] = result
		for k, item := range v {
			result[k] = cloneValue(item, refs)
		}
		return result
	case []any:
		if v == nil {
			return v
		}
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = cloneValue(item, refs)
		}
		return result
	case *sf.Object:
		// An ordered object is cloned as an ordered object: cosmokit is used on
		// config values, whose JavaScript member order must survive a clone.
		if v == nil {
			return v
		}
		key := reflect.ValueOf(v).Pointer()
		if cached, ok := refs[key]; ok {
			return cached
		}
		result := sf.NewObject()
		refs[key] = result
		v.Range(func(member string, item sf.Value) bool {
			result.Set(member, cloneValue(item, refs))
			return true
		})
		return result
	case []byte:
		return append([]byte(nil), v...)
	case time.Time:
		return v
	case *regexp.Regexp:
		if v == nil {
			return v
		}
		return regexp.MustCompile(v.String())
	}
	return source
}

// missing marks an absent object key during DeepEqual.
type missingT struct{}

var missing = missingT{}

// objectMembers views an object value as a Go map for comparison: a plain map
// or an ordered object (its member order is irrelevant to `deepEqual`).
func objectMembers(value any) (map[string]any, bool) {
	switch x := value.(type) {
	case map[string]any:
		return x, true
	case *sf.Object:
		if x == nil {
			return nil, false
		}
		out := make(map[string]any, x.Len())
		x.Range(func(key string, item sf.Value) bool {
			out[key] = item
			return true
		})
		return out, true
	}
	return nil, false
}

// DeepEqual compares values recursively; two volatile references are equal
// regardless of value. Non-strict comparison treats null and undefined (nil
// and an absent key) as equal; strict comparison distinguishes them. Numbers
// compare across Go numeric types; opaque values compare by identity.
func DeepEqual(a, b any, strict bool) bool {
	return deepCompare(a, b, strict, map[uintptr]bool{})
}

func isNullish(value any) bool { return value == nil || value == missing }

func deepCompare(a, b any, strict bool, ancestors map[uintptr]bool) bool {
	if IsVolatile(a) || IsVolatile(b) {
		return IsVolatile(a) && IsVolatile(b)
	}
	if na, ok := ToNumber(a); ok {
		nb, ok := ToNumber(b)
		return ok && na == nb
	}
	if isNullish(a) || isNullish(b) {
		if a == b {
			return true
		}
		return !strict && isNullish(a) && isNullish(b)
	}
	switch x := a.(type) {
	case string, bool:
		return a == b
	case []any:
		y, ok := b.([]any)
		if !ok {
			return false
		}
		if len(x) == 0 && len(y) == 0 {
			return true
		}
		key := reflect.ValueOf(x).Pointer()
		if ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if !deepCompare(x[i], y[i], strict, ancestors) {
				return false
			}
		}
		return true
	case *sf.Object:
		y, ok := objectMembers(b)
		if !ok || x == nil {
			return false
		}
		key := reflect.ValueOf(x).Pointer()
		if ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		if x.Len() != len(y) {
			return false
		}
		matched := true
		x.Range(func(member string, va sf.Value) bool {
			vb, ok := y[member]
			if !ok {
				vb = missing
			}
			if !deepCompare(va, vb, strict, ancestors) {
				matched = false
				return false
			}
			return true
		})
		if !matched {
			return false
		}
		for k, vb := range y {
			if !x.Has(k) && !deepCompare(missing, vb, strict, ancestors) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := objectMembers(b)
		if !ok {
			return false
		}
		key := reflect.ValueOf(x).Pointer()
		if ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		for k, va := range x {
			vb, ok := y[k]
			if !ok {
				vb = missing
			}
			if !deepCompare(va, vb, strict, ancestors) {
				return false
			}
		}
		for k, vb := range y {
			if _, ok := x[k]; !ok && !deepCompare(missing, vb, strict, ancestors) {
				return false
			}
		}
		return true
	case time.Time:
		y, ok := b.(time.Time)
		return ok && x.Equal(y)
	case *url.URL:
		y, ok := b.(*url.URL)
		return ok && x != nil && y != nil && x.String() == y.String()
	case *regexp.Regexp:
		y, ok := b.(*regexp.Regexp)
		return ok && x != nil && y != nil && x.String() == y.String()
	case []byte:
		y, ok := b.([]byte)
		return ok && string(x) == string(y)
	}
	defer func() { _ = recover() }()
	return a == b
}

// Binary groups the binary source helpers (DSH namespace Binary).
var Binary = binaryHelpers{}

type binaryHelpers struct{}

// ToBase64 encodes bytes as standard padded base64.
func (binaryHelpers) ToBase64(source []byte) string { return base64.StdEncoding.EncodeToString(source) }

// FromBase64 decodes base64 the way Node's Buffer does: standard or URL-safe
// alphabet, optional padding, whitespace ignored, decoding stops at the first
// character outside the alphabet.
func (binaryHelpers) FromBase64(source string) []byte {
	var clean strings.Builder
	for _, r := range source {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			clean.WriteRune(r)
		case r == '+' || r == '-':
			clean.WriteByte('+')
		case r == '/' || r == '_':
			clean.WriteByte('/')
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v':
		default:
			goto done
		}
	}
done:
	text := clean.String()
	if len(text)%4 == 1 {
		text = text[:len(text)-1]
	}
	decoded, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		return []byte{}
	}
	return decoded
}

// ToHex encodes bytes as lowercase hex.
func (binaryHelpers) ToHex(source []byte) string { return hex.EncodeToString(source) }

// FromHex decodes hex the way Node's Buffer does: pairs are decoded until the
// first invalid pair; an odd trailing digit is dropped.
func (binaryHelpers) FromHex(source string) []byte {
	result := []byte{}
	for i := 0; i+1 < len(source); i += 2 {
		b, err := hex.DecodeString(source[i : i+2])
		if err != nil {
			break
		}
		result = append(result, b[0])
	}
	return result
}

// IsFinite reports a finite number (helper shared by JSON-value checks).
func IsFinite(value float64) bool { return !math.IsInf(value, 0) && !math.IsNaN(value) }
