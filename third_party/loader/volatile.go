// Port of the volatile-commit half of vendor/loader/src/config/entry.ts
// (`_commitVolatile`, `loader/volatile-update`).
package loader

import (
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// pathKey is the identity of a reference path for lookups.
func pathKey(path []string) string {
	key := ""
	for _, part := range path {
		key += "/" + part
	}
	return key
}

// orderedVolatileEntries lists the volatile references of a parsed config in
// schema declaration order, the order DSH reports them in (a JavaScript
// object's key order, which the validated config follows). Paths outside the
// schema walk keep the sorted order of cosmokit.VolatileEntries.
func orderedVolatileEntries(schema cordis.ConfigSchema, value any) []cosmokit.VolatileEntry {
	all := cosmokit.VolatileEntries(value)
	typed, ok := schema.(*schemastery.Schema)
	if !ok || len(all) == 0 {
		return all
	}
	pending := map[string]cosmokit.VolatileEntry{}
	for _, entry := range all {
		pending[pathKey(entry.Path)] = entry
	}
	out := make([]cosmokit.VolatileEntry, 0, len(all))
	var walk func(node *schemastery.Schema, current any, prefix []string)
	walk = func(node *schemastery.Schema, current any, prefix []string) {
		if _, isRef := current.(*cosmokit.Volatile); isRef {
			if entry, ok := pending[pathKey(prefix)]; ok {
				out = append(out, entry)
				delete(pending, pathKey(prefix))
			}
			return
		}
		if node == nil {
			return
		}
		object, ok := asMap(current)
		if !ok {
			return
		}
		for _, key := range node.DictKeys {
			child, exists := object[key]
			if !exists {
				continue
			}
			walk(node.Dict[key], child, append(prefix, key))
		}
	}
	walk(typed, value, nil)
	for _, entry := range all {
		if rest, ok := pending[pathKey(entry.Path)]; ok {
			out = append(out, rest)
		}
	}
	return out
}

// resolveVolatilePath reads the value at a reference path of a parsed config
// and returns it when it is a volatile reference. `cosmokit.VolatileEntries`
// stops at references, so every path segment names an object key or an array
// index of an ordinary container.
func resolveVolatilePath(value any, path []string) (*cosmokit.Volatile, bool) {
	current := value
	for _, key := range path {
		if ref, ok := current.(*cosmokit.Volatile); ok && ref != nil {
			// A reference is opaque: a path never continues through one.
			return nil, false
		}
		switch container := current.(type) {
		case *sf.Object:
			if container == nil {
				return nil, false
			}
			next, ok := container.Get(key)
			if !ok {
				return nil, false
			}
			current = next
		case map[string]any:
			next, ok := container[key]
			if !ok {
				return nil, false
			}
			current = next
		case []any:
			index, err := strconv.Atoi(key)
			if err != nil || index < 0 || index >= len(container) {
				return nil, false
			}
			current = container[index]
		default:
			return nil, false
		}
	}
	ref, ok := current.(*cosmokit.Volatile)
	if !ok || ref == nil {
		return nil, false
	}
	return ref, true
}
