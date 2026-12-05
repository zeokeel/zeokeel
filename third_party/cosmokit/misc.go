// Port of DSH vendor/cosmokit/src/misc.ts.

package cosmokit

import "sort"

// Dict is a string-keyed JSON object (DSH `Dict`).
type Dict = map[string]any

// IsNullable reports whether value is `null`/`undefined` (Go nil).
func IsNullable(value any) bool { return value == nil }

// IsNonNullable reports whether value is neither `null` nor `undefined`.
func IsNonNullable(value any) bool { return !IsNullable(value) }

// IsPlainObject reports a non-array object value: in Go, a map[string]any
// (DSH: `data && typeof data === 'object' && !Array.isArray(data)`).
func IsPlainObject(value any) bool {
	m, ok := value.(map[string]any)
	return ok && m != nil
}

// FilterKeys returns a new object holding the entries filter accepts.
func FilterKeys[T any](object map[string]T, filter func(key string, value T) bool) map[string]T {
	result := make(map[string]T, len(object))
	for key, value := range object {
		if filter(key, value) {
			result[key] = value
		}
	}
	return result
}

// MapValues maps object values while preserving the key set (alias
// ValueMap).
func MapValues[T, U any](object map[string]T, transform func(value T, key string) U) map[string]U {
	result := make(map[string]U, len(object))
	for key, value := range object {
		result[key] = transform(value, key)
	}
	return result
}

// ValueMap is the DSH alias of MapValues.
func ValueMap[T, U any](object map[string]T, transform func(value T, key string) U) map[string]U {
	return MapValues(object, transform)
}

// Pick copies the selected keys; a nil key list copies every key. Without
// forced, keys whose value is absent are skipped (DSH skips `undefined`).
func Pick(source map[string]any, keys []string, forced bool) map[string]any {
	if keys == nil {
		result := make(map[string]any, len(source))
		for key, value := range source {
			result[key] = value
		}
		return result
	}
	result := map[string]any{}
	for _, key := range keys {
		value, ok := source[key]
		if forced || ok {
			result[key] = value
		}
	}
	return result
}

// Omit returns a shallow copy without the selected keys.
func Omit(source map[string]any, keys []string) map[string]any {
	result := make(map[string]any, len(source))
	for key, value := range source {
		result[key] = value
	}
	for _, key := range keys {
		delete(result, key)
	}
	return result
}

// SortedKeys returns the keys of object in sorted order: the deterministic
// iteration order Go code uses where JavaScript would use insertion order.
func SortedKeys[T any](object map[string]T) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
