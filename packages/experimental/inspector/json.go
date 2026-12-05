// Port of DSH packages/experimental/inspector/src/shared/json.ts.
//
// JSON values admitted by every Inspector cross-realm message. Go's wire values
// are session-format Values (`any`: nil, bool, string, float64, []Value or
// *Object) so that property order, `JSON.stringify` number formatting and
// escaping match the JavaScript carrier byte for byte (HANDOFF D29).

package inspector

import (
	"math"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// InspectorJSONPrimitive is `null | boolean | number | string`; the Go alias
// documents which Go values a primitive may use.
type InspectorJSONPrimitive = sessionformat.Value

// InspectorJSONValue is a recursively JSON-compatible wire value.
type InspectorJSONValue = sessionformat.Value

// InspectorJSONObject is a JSON-compatible object (ordered, JS semantics).
type InspectorJSONObject = sessionformat.Object

// IsJSONValue reports whether a value can cross both an in-process port and a
// JSON WebSocket carrier without coercion (DSH `isJsonValue`). Rejects NaN,
// ±Inf, -0 and any value with a non-JSON type.
func IsJSONValue(value sessionformat.Value) bool {
	return visitJSON(value, map[any]struct{}{})
}

// RequireJSONObject returns value as a JSON object or fails with DSH's
// `inspector protocol: <label> must be a JSON object` message.
func RequireJSONObject(value sessionformat.Value, label string) (*sessionformat.Object, error) {
	object, ok := plainObject(value)
	if !ok || !IsJSONValue(value) {
		return nil, protocolError(label + " must be a JSON object")
	}
	return object, nil
}

// JSONByteLength is the UTF-8 byte length of the encoded wire value
// (`new TextEncoder().encode(JSON.stringify(value)).byteLength`).
func JSONByteLength(value sessionformat.Value) int {
	return len(sessionformat.Stringify(value))
}

// PlainObject reports whether value is a plain object with string own keys.
func PlainObject(value sessionformat.Value) (*sessionformat.Object, bool) {
	return plainObject(value)
}

// plainObject accepts the two Go spellings of a JS plain object: the ordered
// session-format object and a decoded map.
func plainObject(value sessionformat.Value) (*sessionformat.Object, bool) {
	switch typed := value.(type) {
	case *sessionformat.Object:
		if typed == nil {
			return nil, false
		}
		return typed, true
	case map[string]any:
		object := sessionformat.NewObject()
		for key, item := range typed {
			object.Set(key, item)
		}
		return object, true
	default:
		return nil, false
	}
}

// ToObject converts any accepted plain object spelling into the ordered type.
func ToObject(value sessionformat.Value) (*sessionformat.Object, bool) {
	return plainObject(value)
}

// quoteJSONString is `JSON.stringify(string)`.
func quoteJSONString(value string) string {
	return sessionformat.Stringify(value)
}

// quoteJSONStringValue is `JSON.stringify(value)` for a scalar.
func quoteJSONStringValue(value sessionformat.Value) string {
	return sessionformat.Stringify(value)
}

// isNotFinite reports NaN and ±Inf.
func isNotFinite(value float64) bool {
	return math.IsNaN(value) || math.IsInf(value, 0)
}

func visitJSON(value sessionformat.Value, ancestors map[any]struct{}) bool {
	switch typed := value.(type) {
	case nil, bool, string:
		return true
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0) && !(typed == 0 && math.Signbit(typed))
	case float32:
		number := float64(typed)
		return !math.IsNaN(number) && !math.IsInf(number, 0) && !(number == 0 && math.Signbit(number))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case []any:
		if _, seen := ancestors[&typed]; seen {
			return false
		}
		ancestors[&typed] = struct{}{}
		defer delete(ancestors, &typed)
		for _, item := range typed {
			if !visitJSON(item, ancestors) {
				return false
			}
		}
		return true
	case *sessionformat.Object:
		if typed == nil {
			return false
		}
		if _, seen := ancestors[typed]; seen {
			return false
		}
		ancestors[typed] = struct{}{}
		defer delete(ancestors, typed)
		for _, key := range typed.Keys() {
			item, _ := typed.Get(key)
			if !visitJSON(item, ancestors) {
				return false
			}
		}
		return true
	case map[string]any:
		if _, seen := ancestors[&typed]; seen {
			return false
		}
		ancestors[&typed] = struct{}{}
		defer delete(ancestors, &typed)
		for _, item := range typed {
			if !visitJSON(item, ancestors) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
