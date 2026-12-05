// Port of DSH packages/settings/settings/src/schema.ts.
//
// Derive editable forms and plain values from plugin Config schemas.

package settings

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PlainConfig removes runtime references (volatile references) from a
// configuration snapshot, returning detached ordinary values.
func PlainConfig(value any) any {
	switch v := value.(type) {
	case *cosmokit.Volatile:
		return PlainConfig(v.Get())
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = PlainConfig(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = PlainConfig(item)
		}
		return out
	case *sf.Object:
		// An ordered config object (D12): the plain object with the same
		// members.
		if v == nil {
			return nil
		}
		out := make(map[string]any, v.Len())
		v.Range(func(key string, item sf.Value) bool {
			out[key] = PlainConfig(item)
			return true
		})
		return out
	}
	return value
}

// PlainConfigOrdered is PlainConfig for the browser-facing settings view: it
// unwraps volatile cells the same way but keeps an ordered config object
// ordered, because JavaScript sends the row's config with its own member order
// (D12). A plain Go map input stays a map (its order is not carried at all).
func PlainConfigOrdered(value any) any {
	switch v := value.(type) {
	case *cosmokit.Volatile:
		return PlainConfigOrdered(v.Get())
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = PlainConfigOrdered(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = PlainConfigOrdered(item)
		}
		return out
	case *sf.Object:
		if v == nil {
			return nil
		}
		out := sf.NewObject()
		v.Range(func(key string, item sf.Value) bool {
			if converted, ok := sf.FromPlain(PlainConfigOrdered(item)); ok {
				out.Set(key, converted)
			}
			return true
		})
		return out
	}
	return value
}

// plainSchema is `new z(schema.toJSON())` with volatile markers removed,
// secret defaults/required flags dropped, and secrets stripped from every
// other default.
func plainSchema(schema *schemastery.Schema) *schemastery.Schema {
	result := schema.Clone()
	seen := map[*schemastery.Schema]bool{}
	var visit func(node *schemastery.Schema)
	visit = func(node *schemastery.Schema) {
		if node == nil || seen[node] {
			return
		}
		seen[node] = true
		meta := node.Meta()
		meta.Delete("volatile")
		if meta.Role() == "secret" {
			meta.Delete("default")
			meta.Delete("required")
		} else if value, ok := meta.Get("default"); ok {
			redacted := RedactSecrets(node, value, true)
			if redacted.Defined {
				meta.Set("default", redacted.Value)
			} else {
				meta.Delete("default")
			}
		}
		for _, key := range node.DictKeys {
			visit(node.Dict[key])
		}
		visit(node.Inner)
		for _, child := range node.List {
			visit(child)
		}
	}
	visit(result)
	return result
}

// VolatileForm selects fields whose nearest volatile ancestor makes them
// editable without remounting; nil when no field is live.
func VolatileForm(schema *schemastery.Schema) *schemastery.Schema {
	if schema.Meta().Volatile() {
		return plainSchema(schema)
	}
	if schema.Type == "object" {
		var props []schemastery.Prop
		for _, key := range schema.DictKeys {
			if field := VolatileForm(schema.Dict[key]); field != nil {
				props = append(props, schemastery.Field(key, field))
			}
		}
		if len(props) == 0 {
			return nil
		}
		return schemastery.Object(props...)
	}
	return nil
}

// isExpression reports an unevaluated `!!js` node (`{ __jsExpr }`), kept
// whole rather than projected field by field.
func isExpression(value map[string]any) bool {
	_, ok := value["__jsExpr"].(string)
	return ok && len(value) == 1
}

// isExpressionObject is isExpression for an ordered object.
func isExpressionObject(value *sf.Object) bool {
	if value == nil || value.Len() != 1 {
		return false
	}
	_, ok := value.Get("__jsExpr")
	if !ok {
		return false
	}
	expression, _ := value.At("__jsExpr").(string)
	return expression != ""
}

// ProjectForm projects only schema-declared fields of a plain raw or
// resolved config, excluding ordinary configuration.
func ProjectForm(schema *schemastery.Schema, value any) any {
	if object, ok := value.(*sf.Object); ok && schema.Type == "object" && !isExpressionObject(object) {
		// An ordered config object projects to an ordered object in the form's
		// own key order: the form is what the browser sees, so the wire keeps
		// that order instead of a sorted Go map (D12). Members the form does not
		// declare (secrets, ordinary config) are dropped here as in the map
		// branch.
		out := sf.NewObject()
		for _, key := range schema.DictKeys {
			child := schema.Dict[key]
			if child == nil {
				continue
			}
			item, ok := object.Get(key)
			if !ok || item == nil {
				continue
			}
			out.Set(key, ProjectForm(child, item))
		}
		return out
	}
	if m, ok := value.(map[string]any); ok && schema.Type == "object" && !isExpression(m) {
		// A plain map carries no order of its own, so the projection takes the
		// form's declaration order — the order DSH's schema resolves defaults
		// in. The result is still an ordered object: the wire keeps that order
		// instead of a sorted Go map (D12).
		out := sf.NewObject()
		for _, key := range schema.DictKeys {
			// nil is JavaScript `undefined` here: schemastery leaves absent
			// optional fields as nil keys (PARITY.md).
			field := m[key]
			if field == nil {
				continue
			}
			child := schema.Dict[key]
			if child == nil {
				continue
			}
			if projected, ok := sf.FromPlain(ProjectForm(child, field)); ok {
				out.Set(key, projected)
			}
		}
		return out
	}
	return value
}

// IsVolatilePath checks that a field path lies beneath a declared volatile
// node of the complete plugin Config schema.
func IsVolatilePath(schema *schemastery.Schema, path []string) bool {
	if schema.Meta().Volatile() {
		return true
	}
	if len(path) == 0 {
		return false
	}
	child := schema.Dict[path[0]]
	return child != nil && IsVolatilePath(child, path[1:])
}
