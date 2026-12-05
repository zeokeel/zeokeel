// Port of DSH packages/util/values/src/index.ts.
//
// Duplicate-install-safe JSON and immutable-value helpers. In Go a JSON value
// is the shape encoding/json decodes into `any`: nil, bool, float64 (or another
// Go number), string, []any, and map[string]any.

package values

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"weak"
)

// JsonValue is a value that round-trips through JSON without loss: nil, bool,
// a finite number, string, []any of JsonValue, or map[string]any of JsonValue.
type JsonValue = any

// AssertNever marks an unreachable closed-union branch. It always panics with
// DSH's message `unreachable variant[ in <context>]: <rendered>`; context may
// be empty.
func AssertNever(value any, context string) {
	rendered := fmt.Sprint(value)
	if encoded, err := json.Marshal(value); err == nil {
		rendered = string(encoded)
	}
	suffix := ""
	if context != "" {
		suffix = " in " + context
	}
	panic(fmt.Errorf("unreachable variant%s: %s", suffix, rendered))
}

// HasPlainPrototype reports whether a value is a plain array or record: in Go,
// a []any or a map[string]any (DSH: an array or record whose prototype is a
// realm's intrinsic Array/Object prototype or null). Elements and property
// values are not inspected; nil slices/maps are still plain containers.
func HasPlainPrototype(value any) bool {
	switch value.(type) {
	case []any, map[string]any:
		return true
	}
	return false
}

func finiteNumber(value any) (ok bool, isNumber bool) {
	switch number := value.(type) {
	case float64:
		return !math.IsInf(number, 0) && !math.IsNaN(number) && !(number == 0 && math.Signbit(number)), true
	case float32:
		f := float64(number)
		return !math.IsInf(f, 0) && !math.IsNaN(f) && !(f == 0 && math.Signbit(f)), true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return true, true
	}
	return false, false
}

// walkJSONValue validates lossless JSON, optionally materializing a detached
// snapshot. Cycles (a container reachable from itself) fail.
func walkJSONValue(value any, detach bool, ancestors map[uintptr]bool) (any, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, true
	case bool, string:
		return typed, true
	case []any:
		if typed == nil {
			return []any(nil), true
		}
		id := reflect.ValueOf(typed).Pointer()
		if len(typed) > 0 && ancestors[id] {
			return nil, false
		}
		ancestors[id] = true
		defer delete(ancestors, id)
		var target []any
		if detach {
			target = make([]any, len(typed))
		}
		for index, item := range typed {
			child, ok := walkJSONValue(item, detach, ancestors)
			if !ok {
				return nil, false
			}
			if detach {
				target[index] = child
			}
		}
		if detach {
			return target, true
		}
		return typed, true
	case map[string]any:
		if typed == nil {
			return map[string]any(nil), true
		}
		id := reflect.ValueOf(typed).Pointer()
		if ancestors[id] {
			return nil, false
		}
		ancestors[id] = true
		defer delete(ancestors, id)
		var target map[string]any
		if detach {
			target = make(map[string]any, len(typed))
		}
		for key, item := range typed {
			child, ok := walkJSONValue(item, detach, ancestors)
			if !ok {
				return nil, false
			}
			if detach {
				target[key] = child
			}
		}
		if detach {
			return target, true
		}
		return typed, true
	}
	if ok, isNumber := finiteNumber(value); isNumber {
		return value, ok
	}
	return nil, false
}

// SnapshotJsonValue validates and detaches lossless JSON (a deep copy of every
// container). ok is false when the value is not losslessly JSON-serializable:
// a non-finite or negative-zero number, a non-JSON Go type (struct, typed
// slice/map, func, …), or a cycle.
func SnapshotJsonValue(value any) (any, bool) {
	return walkJSONValue(value, true, map[uintptr]bool{})
}

// IsJsonValue tests the same lossless JSON rules as SnapshotJsonValue without
// detaching the value.
func IsJsonValue(value any) bool {
	_, ok := walkJSONValue(value, false, map[uintptr]bool{})
	return ok
}

// DeepEqualJson compares JSON-compatible values structurally. Numbers compare
// by value across Go numeric types.
func DeepEqualJson(a, b any) bool {
	if left, ok := toFloat(a); ok {
		right, ok := toFloat(b)
		return ok && left == right
	}
	switch left := a.(type) {
	case nil:
		return b == nil
	case bool, string:
		return a == b
	case []any:
		right, ok := b.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for index := range left {
			if !DeepEqualJson(left[index], right[index]) {
				return false
			}
		}
		return true
	case map[string]any:
		right, ok := b.(map[string]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for key, item := range left {
			other, present := right[key]
			if !present || !DeepEqualJson(item, other) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func toFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int8:
		return float64(number), true
	case int16:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case uint:
		return float64(number), true
	case uint8:
		return float64(number), true
	case uint16:
		return float64(number), true
	case uint32:
		return float64(number), true
	case uint64:
		return float64(number), true
	case json.Number:
		f, err := number.Float64()
		return f, err == nil
	}
	return 0, false
}

// WeakMapWithValues is a weak-key lookup with a strongly retained iterable set
// of associated values (DSH WeakMapWithValues). Keys are held through
// weak.Pointer, so the map does not keep a key's object alive. Each value must
// belong to only one key; the container performs no automatic cleanup, so
// owners delete associations or Clear at lifecycle end.
//
// The zero value is not ready; use NewWeakMapWithValues. Not safe for
// concurrent use.
type WeakMapWithValues[K any, V comparable] struct {
	keys   map[weak.Pointer[K]]V
	values []V
}

// NewWeakMapWithValues returns an empty container.
func NewWeakMapWithValues[K any, V comparable]() *WeakMapWithValues[K, V] {
	return &WeakMapWithValues[K, V]{keys: map[weak.Pointer[K]]V{}}
}

// Get reads the value associated with key.
func (m *WeakMapWithValues[K, V]) Get(key *K) (V, bool) {
	value, ok := m.keys[weak.Make(key)]
	return value, ok
}

// Has tests whether key has an association.
func (m *WeakMapWithValues[K, V]) Has(key *K) bool {
	_, ok := m.keys[weak.Make(key)]
	return ok
}

// Set associates key with one caller-unique value and returns the container.
func (m *WeakMapWithValues[K, V]) Set(key *K, value V) *WeakMapWithValues[K, V] {
	handle := weak.Make(key)
	if previous, ok := m.keys[handle]; ok {
		if previous == value {
			return m
		}
		m.removeValue(previous)
	}
	m.keys[handle] = value
	m.addValue(value)
	return m
}

// Delete removes one association and its strongly retained value, reporting
// whether one was removed.
func (m *WeakMapWithValues[K, V]) Delete(key *K) bool {
	handle := weak.Make(key)
	value, ok := m.keys[handle]
	if !ok {
		return false
	}
	delete(m.keys, handle)
	m.removeValue(value)
	return true
}

// Clear removes every association and strongly retained value.
func (m *WeakMapWithValues[K, V]) Clear() {
	m.keys = map[weak.Pointer[K]]V{}
	m.values = nil
}

// Values returns the live strongly retained values in insertion order (a
// copy).
func (m *WeakMapWithValues[K, V]) Values() []V {
	return append([]V(nil), m.values...)
}

func (m *WeakMapWithValues[K, V]) addValue(value V) {
	for _, existing := range m.values {
		if existing == value {
			return
		}
	}
	m.values = append(m.values, value)
}

func (m *WeakMapWithValues[K, V]) removeValue(value V) {
	for index, existing := range m.values {
		if existing == value {
			m.values = append(m.values[:index], m.values[index+1:]...)
			return
		}
	}
}
