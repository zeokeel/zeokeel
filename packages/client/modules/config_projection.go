// Port of DSH packages/client/modules/src/config-projection.ts.
//
// Projection of one running plugin's Config onto the values the browser may
// receive: top-level volatile fields only, with every `role('secret')`
// position removed, including positions inside volatile objects,
// dictionaries, and arrays.

package modules

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// A Config schema is a third_party/schemastery node; the projection reads its
// Type, Dict/DictKeys, Inner, List and the meta `role` / `volatile` keys.

// reference is a volatile field of a parsed Config: DSH detects it
// structurally by a `get` method (`*cosmokit.Volatile` in Go).
type reference interface{ Get() any }

func isRecord(value any) (map[string]any, bool) {
	// An effective config read from a YAML file is an ordered session-format
	// object (D12); its members read the same way.
	return sf.Members(value)
}

func metaOf(node *schemastery.Schema) (role string, volatile bool) {
	if meta := node.Meta(); meta != nil {
		return meta.Role(), meta.Volatile()
	}
	return "", false
}

func isVolatile(node *schemastery.Schema) bool {
	_, volatile := metaOf(node)
	return volatile
}

// dictKeys is the object's declaration order; keys missing from DictKeys
// follow in map order.
func dictKeys(n *schemastery.Schema) []string {
	keys := append([]string(nil), n.DictKeys...)
	seen := map[string]bool{}
	for _, k := range keys {
		seen[k] = true
	}
	for k := range n.Dict {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	return keys
}

// part reads a child field Schemastery always sets for the node types that use it.
func part(node *schemastery.Schema, key string) error {
	missing := false
	switch key {
	case "dict":
		missing = node.Dict == nil
	case "inner":
		missing = node.Inner == nil
	case "list":
		missing = node.List == nil
	}
	if missing {
		return fmt.Errorf("client-modules: %s schema has no %s", node.Type, key)
	}
	return nil
}

// undefined marks a stripped (absent) value.
type undefinedT struct{}

var undefined any = undefinedT{}

// stripSecrets applies every union branch, so a field any branch declares secret is removed.
func stripSecrets(node *schemastery.Schema, value any) (any, error) {
	if role, _ := metaOf(node); value == undefined || role == "secret" {
		return undefined, nil
	}
	switch node.Type {
	case "object":
		record, ok := isRecord(value)
		if !ok {
			return value, nil
		}
		if err := part(node, "dict"); err != nil {
			return nil, err
		}
		// Keys this branch does not declare stay, so union and intersection
		// members do not drop each other's fields. Declared members keep the
		// schema's declaration order (DSH builds the object by resolving the
		// schema's dict in that order).
		var undeclared []jsField
		for _, key := range sortedKeys(record) {
			if _, declared := node.Dict[key]; !declared {
				undeclared = append(undeclared, jsField{key, record[key]})
			}
		}
		out := make(jsObject, 0, len(record))
		out = append(out, undeclared...)
		for _, key := range dictKeys(node) {
			entry, present := record[key]
			if !present {
				continue
			}
			stripped, err := stripSecrets(node.Dict[key], entry)
			if err != nil {
				return nil, err
			}
			if stripped != undefined {
				out = append(out, jsField{key, stripped})
			}
		}
		return out, nil
	case "dict":
		if err := part(node, "inner"); err != nil {
			return nil, err
		}
		record, ok := isRecord(value)
		if !ok {
			return value, nil
		}
		// A dictionary's members keep the source object's order; Go's validated
		// config holds them in a map, so they are published in sorted key order
		// (DSH: the order the config source declared).
		out := make(jsObject, 0, len(record))
		for _, key := range sortedKeys(record) {
			stripped, err := stripSecrets(node.Inner, record[key])
			if err != nil {
				return nil, err
			}
			if stripped != undefined {
				out = append(out, jsField{key, stripped})
			}
		}
		return out, nil
	case "array":
		list, ok := value.([]any)
		if !ok {
			return value, nil
		}
		if err := part(node, "inner"); err != nil {
			return nil, err
		}
		// A secret array item is dropped from the list rather than replaced by a placeholder.
		out := []any{}
		for _, entry := range list {
			stripped, err := stripSecrets(node.Inner, entry)
			if err != nil {
				return nil, err
			}
			if stripped != undefined {
				out = append(out, stripped)
			}
		}
		return out, nil
	case "union", "intersect":
		if err := part(node, "list"); err != nil {
			return nil, err
		}
		current := value
		for _, child := range node.List {
			next, err := stripSecrets(child, current)
			if err != nil {
				return nil, err
			}
			current = next
		}
		return current, nil
	case "transform":
		if err := part(node, "inner"); err != nil {
			return nil, err
		}
		return stripSecrets(node.Inner, value)
	default:
		return value, nil
	}
}

type namedNode struct {
	key  string
	node *schemastery.Schema
}

// topFields lists the top-level object fields of a Config schema;
// intersections contribute the fields of each object member.
func topFields(node *schemastery.Schema) []namedNode {
	switch node.Type {
	case "object":
		var out []namedNode
		for _, key := range dictKeys(node) {
			out = append(out, namedNode{key, node.Dict[key]})
		}
		return out
	case "intersect":
		var out []namedNode
		for _, child := range node.List {
			out = append(out, topFields(child)...)
		}
		return out
	}
	return nil
}

// HasSyncedFields reports whether a Config schema declares a top-level
// volatile field, the only fields synced to the browser.
func HasSyncedFields(schema *schemastery.Schema) bool {
	for _, field := range topFields(schema) {
		if isVolatile(field.node) {
			return true
		}
	}
	return false
}

// SyncedValues projects a running plugin's effective Config onto its
// browser-synced values; nil when the schema declares no top-level volatile
// field. A value that is not lossless JSON is an error.
func SyncedValues(schema *schemastery.Schema, effective any, id string) (SyncedConfigValues, error) {
	var fields []namedNode
	for _, field := range topFields(schema) {
		if isVolatile(field.node) {
			fields = append(fields, field)
		}
	}
	if len(fields) == 0 {
		return nil, nil
	}
	source, _ := isRecord(effective)
	values := SyncedConfigValues{}
	for _, field := range fields {
		raw, present := source[field.key]
		if !present {
			raw = undefined
		}
		if ref, ok := raw.(reference); ok {
			raw = ref.Get()
		}
		// A volatile field the validated Config holds as a reference to nil is an
		// absent optional field (JS `undefined` when DSH reads `ref.get()`), so the
		// row omits it instead of publishing `null`.
		if raw == nil {
			continue
		}
		stripped, err := stripSecrets(field.node, raw)
		if err != nil {
			return nil, err
		}
		if stripped == undefined {
			continue
		}
		encoded, err := json.Marshal(stripped)
		var roundTrip any
		if err == nil {
			roundTrip, err = decodeJSON(encoded)
		}
		if err != nil || !reflect.DeepEqual(roundTrip, jsUnordered(stripped)) {
			return nil, fmt.Errorf("client-modules: %s Config field %s is not lossless JSON and cannot be synced to the browser", id, field.key)
		}
		// The stripped value keeps the object member order the schema declares
		// (DSH publishes `JSON.parse(JSON.stringify(stripped))`, which preserves
		// insertion order); the round trip above only validates losslessness.
		values = append(values, jsField{field.key, stripped})
	}
	return values, nil
}

// jsUnordered drops the member order and converts Go integer kinds to float64,
// so a value compares equal to its JSON round trip (both order- and
// number-kind-insensitive, as DSH's `JSON.parse(JSON.stringify(value))` check is).
func jsUnordered(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = jsUnordered(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = jsUnordered(item)
		}
		return out
	case jsObject:
		out := make(map[string]any, len(v))
		for _, field := range v {
			out[field.Key] = jsUnordered(field.Value)
		}
		return out
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return value
}
