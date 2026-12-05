// Port of DSH packages/settings/settings/src/redact.ts.
//
// Structural secret redaction for settings values. `role('secret')` fields are
// removed from a value before it crosses a wire boundary; a sidecar records
// each schema-declared secret position and whether it currently holds a
// value, so a configuration surface can render a write-only input without
// ever receiving the secret itself.

package settings

import (
	"sort"
	"strconv"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// RedactedSecret is one schema-declared secret position inside a redacted
// value.
type RedactedSecret struct {
	// Path from the section root to the removed field (concrete dict keys and
	// array indexes included).
	Path []string `json:"path"`
	// Set reports whether the field held a value before redaction.
	Set bool `json:"set"`
}

// RedactedValue is a value with every `role('secret')` field removed, plus
// the removal record.
type RedactedValue struct {
	// Value is a detached copy of the input with secret fields absent; nil
	// when Defined is false (JavaScript `undefined`).
	Value any
	// Defined is false when the redacted value is `undefined`.
	Defined bool
	// Secrets lists every reachable secret position.
	Secrets []RedactedSecret
}

// orderedValue keeps an ordered rebuild inside the ordered model: the values a
// walk returns can be plain maps (an undeclared member is copied verbatim).
func orderedValue(object *sf.Object) any {
	if converted, ok := sf.FromPlain(object); ok {
		return converted
	}
	return object
}

func appendPath(path []string, key string) []string {
	out := make([]string, len(path), len(path)+1)
	copy(out, path)
	return append(out, key)
}

// walk returns the stripped value and whether it is defined.
func walk(node *schemastery.Schema, value any, defined bool, path []string, secrets *[]RedactedSecret) (any, bool) {
	if node == nil {
		return value, defined
	}
	if node.Meta() != nil && node.Meta().Role() == "secret" {
		*secrets = append(*secrets, RedactedSecret{Path: path, Set: defined})
		return nil, false
	}
	switch node.Type {
	case "object":
		// An ordered config object (D12) is redacted like a record, and the
		// rebuilt value keeps its kind so the wire keeps the member order the
		// row was written with. A plain Go map still rebuilds a map, whose
		// members Go serialises in sorted order as before.
		ordered, isOrdered := value.(*sf.Object)
		source, isMap := value.(map[string]any)
		if !defined {
			isOrdered, isMap = false, false
		}
		if ordered != nil {
			isOrdered = true
		}
		isRecord := isOrdered || isMap
		var rebuilt *sf.Object
		plain := map[string]any{}
		set := func(key string, entry any) {
			if isOrdered {
				rebuilt.Set(key, entry)
				return
			}
			plain[key] = entry
		}
		if isOrdered {
			rebuilt = sf.NewObject()
			ordered.Range(func(key string, item sf.Value) bool {
				if _, declared := node.Dict[key]; declared {
					return true
				}
				rebuilt.Set(key, item)
				return true
			})
		} else if isMap {
			for key, entry := range source {
				if _, declared := node.Dict[key]; declared {
					continue
				}
				plain[key] = entry
			}
		}
		for _, key := range node.DictKeys {
			var child any
			present := false
			if isOrdered {
				child, present = ordered.Get(key)
			} else if isMap {
				child, present = source[key]
			}
			if stripped, ok := walk(node.Dict[key], child, present, appendPath(path, key), secrets); ok {
				set(key, stripped)
			}
		}
		if !isRecord && ((isOrdered && rebuilt.Len() == 0) || (!isOrdered && len(plain) == 0)) {
			return value, defined
		}
		if isOrdered {
			return orderedValue(rebuilt), true
		}
		return plain, true
	case "dict":
		if !defined {
			return value, defined
		}
		if ordered, ok := value.(*sf.Object); ok && ordered != nil {
			rebuilt := sf.NewObject()
			ordered.Range(func(key string, item sf.Value) bool {
				if stripped, ok := walk(node.Inner, item, true, appendPath(path, key), secrets); ok {
					rebuilt.Set(key, stripped)
				}
				return true
			})
			return orderedValue(rebuilt), true
		}
		source, isRecord := value.(map[string]any)
		if !isRecord {
			return value, defined
		}
		rebuilt := map[string]any{}
		for _, key := range sortedKeys(source) {
			if stripped, ok := walk(node.Inner, source[key], true, appendPath(path, key), secrets); ok {
				rebuilt[key] = stripped
			}
		}
		return rebuilt, true
	case "array":
		list, isArray := value.([]any)
		if !defined || !isArray {
			return value, defined
		}
		out := make([]any, len(list))
		for i, entry := range list {
			out[i], _ = walk(node.Inner, entry, true, appendPath(path, strconv.Itoa(i)), secrets)
		}
		return out, true
	case "union", "intersect":
		for _, child := range node.List {
			value, defined = walk(child, value, defined, path, secrets)
		}
		return value, defined
	case "transform":
		return walk(node.Inner, value, defined, path, secrets)
	default:
		return value, defined
	}
}

// RedactSecrets removes every `role('secret')` field a schema declares from
// value. Every union branch is visited, conservatively removing any field
// declared secret by a branch. The input is never mutated. defined=false is
// JavaScript `undefined`: the result still enumerates object-property
// secret slots.
func RedactSecrets(schema *schemastery.Schema, value any, defined bool) RedactedValue {
	var secrets []RedactedSecret
	stripped, ok := walk(schema, value, defined, []string{}, &secrets)
	positions := []RedactedSecret{}
	index := map[string]int{}
	for _, secret := range secrets {
		key := strings.Join(secret.Path, "\x00") + "\x01" + strconv.Itoa(len(secret.Path))
		if at, seen := index[key]; seen {
			positions[at].Set = positions[at].Set || secret.Set
			continue
		}
		index[key] = len(positions)
		positions = append(positions, secret)
	}
	return RedactedValue{Value: stripped, Defined: ok, Secrets: positions}
}

// sortedKeys orders a map's keys; Go maps carry no insertion order (PARITY.md).
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
