// Go-only: JSON value helpers standing in for the JS runtime checks DSH
// performs on plain objects (typeof, Object.hasOwn, Number.isSafeInteger),
// plus the lossless snapshot of arbitrary Go payloads.

package session

import (
	"encoding/json"
	"math"
	"reflect"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// record returns v as a JSON object (DSH isRecord: object, not array/null).
func record(v sf.Value) (*sf.Object, bool) {
	o, ok := v.(*sf.Object)
	return o, ok && o != nil
}

// get reads one member, Undefined when v is not an object or lacks key.
func get(v sf.Value, key string) sf.Value {
	o, ok := record(v)
	if !ok {
		return sf.Undefined
	}
	return o.At(key)
}

// has is Object.hasOwn.
func has(v sf.Value, key string) bool {
	o, ok := record(v)
	return ok && o.Has(key)
}

func isNumber(v sf.Value) (float64, bool) {
	switch v.(type) {
	case float64, int, int64:
		return sf.AsNumber(v)
	}
	return 0, false
}

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(v sf.Value) bool {
	n, ok := isNumber(v)
	return ok && !math.IsInf(n, 0) && n == math.Trunc(n) && math.Abs(n) <= MaxSafeInteger
}

// isEventSeq: a non-negative safe integer that is not -0.
func isEventSeq(v sf.Value) bool {
	if !isSafeInteger(v) {
		return false
	}
	n, _ := isNumber(v)
	return n >= 0 && !(n == 0 && math.Signbit(n))
}

func isString(v sf.Value) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func isArray(v sf.Value) ([]sf.Value, bool) {
	a, ok := v.([]sf.Value)
	return a, ok
}

// ToJSONValue snapshots a payload into the lossless JSON value model
// (snapshotJsonValue): sf values are deep-copied; any other Go value goes
// through encoding/json and keeps its marshalled member order. It reports
// false when the value is not losslessly JSON-serializable (NaN, ±Inf, -0,
// functions, channels, cycles, ...).
func ToJSONValue(value any) (sf.Value, bool) {
	if containsUndefinedValue(value, 0) {
		return nil, false
	}
	if isPlainJSON(value, 0) {
		return sf.CloneJSON(value)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	parsed, err := sf.ParseJSON(raw)
	if err != nil {
		return nil, false
	}
	// The parse already detached the value; re-check the lossless domain
	// (encoding/json writes -0 for negative zero).
	if !sf.IsJSONValue(parsed) {
		return nil, false
	}
	return parsed, true
}

// containsUndefinedValue reports whether value holds an undefined anywhere.
// DSH's snapshotJsonValue refuses such a value (`undefined` is not JSON), so
// the Go snapshot must too — encoding/json would silently drop the member
// instead (an sf.Object with an undefined value marshals to `{}`).
func containsUndefinedValue(value any, depth int) bool {
	if depth > 10000 {
		return false
	}
	if sf.IsUndefined(value) {
		return true
	}
	switch x := value.(type) {
	case *sf.Object:
		if x == nil {
			return false
		}
		for _, key := range x.Keys() {
			item, _ := x.Get(key)
			if containsUndefinedValue(item, depth+1) {
				return true
			}
		}
		return false
	case []sf.Value:
		for _, item := range x {
			if containsUndefinedValue(item, depth+1) {
				return true
			}
		}
		return false
	case map[string]any:
		for _, item := range x {
			if containsUndefinedValue(item, depth+1) {
				return true
			}
		}
		return false
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return false
		}
		return containsUndefinedValue(rv.Elem().Interface(), depth+1)
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			if containsUndefinedValue(rv.Index(i).Interface(), depth+1) {
				return true
			}
		}
	case reflect.Map:
		iter := rv.MapRange()
		for iter.Next() {
			if containsUndefinedValue(iter.Value().Interface(), depth+1) {
				return true
			}
		}
	case reflect.Struct:
		for i := 0; i < rv.NumField(); i++ {
			if containsUndefinedValue(rv.Field(i).Interface(), depth+1) {
				return true
			}
		}
	}
	return false
}

// isPlainJSON reports whether value is built only from sf JSON value types.
func isPlainJSON(value any, depth int) bool {
	if depth > 10000 {
		return false
	}
	switch x := value.(type) {
	case nil, bool, string, float64, int:
		return true
	case *sf.Object:
		if x == nil {
			return false
		}
		ok := true
		x.Range(func(_ string, v sf.Value) bool {
			ok = isPlainJSON(v, depth+1)
			return ok
		})
		return ok
	case []sf.Value:
		for _, it := range x {
			if !isPlainJSON(it, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}
