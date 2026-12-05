// Go-only helpers standing in for the @deepseek-ai/cosmokit functions and the
// JS built-ins (`structuredClone`, `deepEqual`, `isNullable`) that
// vendor/loader and vendor/include use on plain config objects.
package loader

import (
	"sort"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// asMap views a plain object (map[string]any, EntryOptions or a named map of
// the same shape) as a map.
func asMap(v any) (map[string]any, bool) {
	switch x := v.(type) {
	case map[string]any:
		return x, x != nil
	case EntryOptions:
		return map[string]any(x), x != nil
	case interface{ AsMap() map[string]any }:
		m := x.AsMap()
		return m, m != nil
	case *sf.Object:
		// An ordered object reads like a map (member order is irrelevant to a
		// caller that only looks keys up); the copy keeps the ordered value
		// itself untouched.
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

// orderedObjectOf views a value as a session-format ordered object: the shape a
// YAML mapping arrives in and the shape a config keeps through the loader, so
// the plugin receives the declaration order the file wrote (D12).
func orderedObjectOf(v any) (*sf.Object, bool) {
	object, ok := v.(*sf.Object)
	return object, ok && object != nil
}

// AsMap exposes asMap for sibling packages (include).
func AsMap(v any) (map[string]any, bool) { return asMap(v) }

// asSlice views a list value as []any.
func asSlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []EntryOptions:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	case []string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	}
	return nil, false
}

// AsSlice exposes asSlice for sibling packages (include).
func AsSlice(v any) ([]any, bool) { return asSlice(v) }

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Clone is `structuredClone` for config values: maps and lists are copied
// deeply (named map types are kept), scalars and JsExpr are shared.
func Clone(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = Clone(item)
		}
		return out
	case EntryOptions:
		if x == nil {
			return x
		}
		return EntryOptions(cloneMap(x))
	case map[string]any:
		if x == nil {
			return x
		}
		return cloneMap(x)
	case []EntryOptions:
		out := make([]EntryOptions, len(x))
		for i, item := range x {
			out[i] = Clone(item).(EntryOptions)
		}
		return out
	case *sf.Object:
		// structuredClone keeps the member order of an object.
		if x == nil {
			return x
		}
		out := sf.NewObject()
		x.Range(func(key string, item sf.Value) bool {
			out.Set(key, Clone(item))
			return true
		})
		return out
	}
	return v
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, item := range m {
		out[k] = Clone(item)
	}
	return out
}

// DeepEqual is cosmokit `deepEqual` for config values.
func DeepEqual(a, b any) bool {
	if ea, ok := jsExprOf(a); ok {
		eb, ok := jsExprOf(b)
		return ok && ea == eb
	}
	if sa, ok := asSlice(a); ok {
		sb, ok := asSlice(b)
		if !ok || len(sa) != len(sb) {
			return false
		}
		for i := range sa {
			if !DeepEqual(sa[i], sb[i]) {
				return false
			}
		}
		return true
	}
	if ma, ok := asMap(a); ok {
		mb, ok := asMap(b)
		if !ok || len(ma) != len(mb) {
			return false
		}
		for k, va := range ma {
			vb, ok := mb[k]
			if !ok || !DeepEqual(va, vb) {
				return false
			}
		}
		return true
	}
	if _, ok := asMap(b); ok {
		return false
	}
	if _, ok := asSlice(b); ok {
		return false
	}
	defer func() { _ = recover() }() // incomparable host values
	return a == b
}

func isNullable(v any) bool { return v == nil || v == Undefined }
