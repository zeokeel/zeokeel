// Go-only integration: *Schema as a cordis.ConfigSchema, and decoding a
// validated config into Go structs.

package schemastery

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

var _ cordis.ConfigSchema = (*Schema)(nil)

// Validate implements cordis.ConfigSchema: it validates a deep copy of value
// (DSH `Config['~standard'].validate(config)`), so the Loader's raw config is
// never rewritten.
func (s *Schema) Validate(v cordis.Value) (cordis.Value, error) {
	result, err := Resolve(cosmokit.Clone(v), s, &Options{}, false)
	if err != nil {
		return nil, err
	}
	if s.Refine != nil {
		if err := s.Refine(result.Value); err != nil {
			return nil, err
		}
	}
	return result.Value, nil
}

// WithRefine returns a copy whose Validate also runs refine on the resolved
// value (Go spelling of a DSH config that wraps `Config['~standard'].validate`
// to add a cross-field check). The schema JSON is unchanged.
func (s *Schema) WithRefine(refine func(value any) error) *Schema {
	out := s.copy()
	out.Refine = refine
	return out
}

// Merge implements cordis.ConfigSchema: object layers merge per key (higher
// layers win); a non-object layer replaces everything below it.
func (s *Schema) Merge(base cordis.Value, overrides []cordis.Value) cordis.Value {
	merged := base
	for _, layer := range overrides {
		top, ok1 := layer.(map[string]any)
		bottom, ok2 := merged.(map[string]any)
		if !ok1 || !ok2 {
			if layer != nil {
				merged = layer
			}
			continue
		}
		next := make(map[string]any, len(bottom)+len(top))
		for key, item := range bottom {
			next[key] = item
		}
		for key, item := range top {
			next[key] = item
		}
		merged = next
	}
	return merged
}

// Decode stores a validated config value into out (a pointer to a struct,
// map or slice) through encoding/json; json tags name the DSH config keys.
// Volatile references decode as their current snapshot, except into fields of
// type *cosmokit.Volatile, which receive the reference itself (top-level and
// nested struct fields along the reference's fixed object path).
func Decode(v any, out any) error {
	encoded, err := json.Marshal(jsonSafe(v))
	if err != nil {
		return fmt.Errorf("schemastery: cannot decode config: %w", err)
	}
	if err := json.Unmarshal(encoded, out); err != nil {
		return fmt.Errorf("schemastery: cannot decode config: %w", err)
	}
	for _, entry := range cosmokit.VolatileEntries(v) {
		assignVolatile(reflect.ValueOf(out), entry.Path, entry.Ref)
	}
	return nil
}

// Parse validates value with schema and decodes the output into a T.
func Parse[T any](schema *Schema, v any) (T, error) {
	var out T
	validated, err := schema.Validate(v)
	if err != nil {
		return out, err
	}
	err = Decode(validated, &out)
	return out, err
}

// jsonSafe replaces values encoding/json cannot encode (non-finite numbers)
// the way JSON.stringify does. An ordered config object encodes like the plain
// object with the same members (its order is irrelevant to a struct decode);
// its members are still filtered and made JSON-safe.
func jsonSafe(v any) any {
	switch x := v.(type) {
	case *sf.Object:
		if x == nil {
			return nil
		}
		out := make(map[string]any, x.Len())
		x.Range(func(key string, item sf.Value) bool {
			if isFunc(item) {
				return true
			}
			out[key] = jsonSafe(item)
			return true
		})
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, item := range x {
			if isFunc(item) {
				continue
			}
			out[key] = jsonSafe(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = jsonSafe(item)
		}
		return out
	case float64:
		if !cosmokit.IsFinite(x) {
			return nil
		}
	}
	return v
}

var volatileType = reflect.TypeFor[*cosmokit.Volatile]()

func assignVolatile(target reflect.Value, path []string, ref *cosmokit.Volatile) {
	for target.Kind() == reflect.Pointer || target.Kind() == reflect.Interface {
		if target.IsNil() {
			return
		}
		target = target.Elem()
	}
	if len(path) == 0 {
		return
	}
	if target.Kind() != reflect.Struct {
		return
	}
	field, ok := structField(target, path[0])
	if !ok {
		return
	}
	if len(path) == 1 {
		if field.Type() == volatileType && field.CanSet() {
			field.Set(reflect.ValueOf(ref))
		}
		return
	}
	assignVolatile(field.Addr(), path[1:], ref)
}

func structField(target reflect.Value, key string) (reflect.Value, bool) {
	typ := target.Type()
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		name := field.Name
		if tag, ok := field.Tag.Lookup("json"); ok {
			tagName, _, _ := strings.Cut(tag, ",")
			if tagName == "-" {
				continue
			}
			if tagName != "" {
				name = tagName
			}
		}
		if name == key || (field.Tag.Get("json") == "" && strings.EqualFold(name, key)) {
			return target.Field(i), true
		}
	}
	return reflect.Value{}, false
}
