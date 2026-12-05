// Port of DSH vendor/cosmokit/src/volatile.ts: stable config references whose
// immutable snapshot is replaced only by the owning runtime.

package cosmokit

import (
	"encoding/json"
	"errors"
	"reflect"
	"sync"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Volatile is a stable config reference: keep the reference, or capture its
// value for one operation only (DSH `Volatile<T>`). The snapshot returned by
// Get is shared and must be treated as read-only (DSH freezes it).
type Volatile struct {
	mu      sync.RWMutex
	current any
}

// Get returns the current immutable snapshot (nil for an absent value).
func (v *Volatile) Get() any {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.current
}

// MarshalJSON encodes the current snapshot (Go-only: lets a validated config
// holding references decode into Go structs through encoding/json).
func (v *Volatile) MarshalJSON() ([]byte, error) { return json.Marshal(v.Get()) }

// UnmarshalJSON makes the reference hold the decoded JSON value (Go-only:
// lets a struct field of type *Volatile decode from JSON).
func (v *Volatile) UnmarshalJSON(data []byte) error {
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	v.write(decoded)
	return nil
}

func (v *Volatile) write(value any) {
	v.mu.Lock()
	v.current = value
	v.mu.Unlock()
}

// Snapshot errors (DSH TypeError messages).
var (
	ErrVolatileFunction = errors.New("volatile config cannot contain functions")
	ErrVolatileCycle    = errors.New("volatile config cannot contain cycles")
	ErrVolatilePlain    = errors.New("volatile config objects must be plain objects or arrays")
)

func snapshot(value any, ancestors map[uintptr]bool) (any, error) {
	switch v := value.(type) {
	case nil, bool, string:
		return v, nil
	case []any:
		key := reflect.ValueOf(v).Pointer()
		if len(v) > 0 && ancestors[key] {
			return nil, ErrVolatileCycle
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		result := make([]any, len(v))
		for i, item := range v {
			copied, err := snapshot(item, ancestors)
			if err != nil {
				return nil, err
			}
			result[i] = copied
		}
		return result, nil
	case *sf.Object:
		// An ordered config object snapshots as an ordered object, so its
		// JavaScript member order survives a volatile commit.
		if v == nil {
			return nil, nil
		}
		key := reflect.ValueOf(v).Pointer()
		if ancestors[key] {
			return nil, ErrVolatileCycle
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		result := sf.NewObject()
		var failure error
		v.Range(func(member string, item sf.Value) bool {
			copied, err := snapshot(item, ancestors)
			if err != nil {
				failure = err
				return false
			}
			result.Set(member, copied)
			return true
		})
		if failure != nil {
			return nil, failure
		}
		return result, nil
	case map[string]any:
		if v == nil {
			return nil, nil
		}
		key := reflect.ValueOf(v).Pointer()
		if ancestors[key] {
			return nil, ErrVolatileCycle
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		result := make(map[string]any, len(v))
		for k, item := range v {
			copied, err := snapshot(item, ancestors)
			if err != nil {
				return nil, err
			}
			result[k] = copied
		}
		return result, nil
	}
	if _, ok := ToNumber(value); ok {
		return value, nil
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Func:
		return nil, ErrVolatileFunction
	case reflect.Slice, reflect.Array:
		if _, isBytes := value.([]byte); !isBytes {
			list := make([]any, rv.Len())
			for i := range list {
				list[i] = rv.Index(i).Interface()
			}
			return snapshot(list, ancestors)
		}
	case reflect.Map:
		if rv.Type().Key().Kind() == reflect.String {
			object := make(map[string]any, rv.Len())
			for _, key := range rv.MapKeys() {
				object[key.String()] = rv.MapIndex(key).Interface()
			}
			return snapshot(object, ancestors)
		}
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return rv.Bool(), nil
	}
	return nil, ErrVolatilePlain
}

// CreateVolatile creates a detached reference holding an immutable copy of
// value; functions, cycles and non-plain objects are rejected.
func CreateVolatile(value any) (*Volatile, error) {
	current, err := snapshot(value, map[uintptr]bool{})
	if err != nil {
		return nil, err
	}
	return &Volatile{current: current}, nil
}

// IsVolatile reports whether value is a volatile reference.
func IsVolatile(value any) bool {
	v, ok := value.(*Volatile)
	return ok && v != nil
}

// VolatileEntry is one reference found by VolatileEntries.
type VolatileEntry struct {
	Path []string
	Ref  *Volatile
}

// VolatileEntries collects the references in a parsed config and their
// object-key paths (an empty path for a root reference), without descending
// into snapshots or opaque values. Object keys are visited in sorted order.
func VolatileEntries(value any) []VolatileEntry {
	ancestors := map[uintptr]bool{}
	var visit func(value any, path []string) []VolatileEntry
	visit = func(value any, path []string) []VolatileEntry {
		if ref, ok := value.(*Volatile); ok && ref != nil {
			return []VolatileEntry{{Path: append([]string{}, path...), Ref: ref}}
		}
		var out []VolatileEntry
		switch v := value.(type) {
		case *sf.Object:
			if v == nil {
				return nil
			}
			key := reflect.ValueOf(v).Pointer()
			if ancestors[key] {
				return nil
			}
			ancestors[key] = true
			defer delete(ancestors, key)
			v.Range(func(member string, item sf.Value) bool {
				out = append(out, visit(item, append(path, member))...)
				return true
			})
		case map[string]any:
			key := reflect.ValueOf(v).Pointer()
			if v == nil || ancestors[key] {
				return nil
			}
			ancestors[key] = true
			defer delete(ancestors, key)
			for _, k := range SortedKeys(v) {
				out = append(out, visit(v[k], append(path, k))...)
			}
		case []any:
			if len(v) == 0 {
				return nil
			}
			key := reflect.ValueOf(v).Pointer()
			if ancestors[key] {
				return nil
			}
			ancestors[key] = true
			defer delete(ancestors, key)
			for i, item := range v {
				out = append(out, visit(item, append(path, itoa(i)))...)
			}
		}
		return out
	}
	return visit(value, []string{})
}

// UpdateVolatile commits an already validated snapshot from source into the
// owning plugin's stable reference target.
func UpdateVolatile(target, source *Volatile) { target.write(source.Get()) }
