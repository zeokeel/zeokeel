// Go-only runtime support for the generated union wrappers.

package v4events

import (
	"bytes"
	"encoding/json"
	"fmt"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// JSONValue is a lossless, order-preserving JSON value used where the schema
// names an opaque or non-discriminated type (DSH JsonValue, `unknown`, or a
// union without a literal discriminant).
type JSONValue struct{ V sf.Value }

// IsZero reports whether the value is absent (for omitzero).
func (v JSONValue) IsZero() bool { return v.V == nil }

// MarshalJSON encodes with JSON.stringify semantics.
func (v JSONValue) MarshalJSON() ([]byte, error) {
	if v.V == nil {
		return []byte("null"), nil
	}
	return sf.MarshalJS(v.V)
}

// UnmarshalJSON decodes with JSON.parse semantics.
func (v *JSONValue) UnmarshalJSON(b []byte) error {
	parsed, err := sf.ParseJSON(b)
	if err != nil {
		return err
	}
	v.V = parsed
	return nil
}

// unionVariant describes one discriminated object variant.
// discriminant holds the literal properties shared by every member of the
// union; literals holds all of this member's required literal properties;
// keys lists every declared property and required the required ones.
type unionVariant struct {
	discriminant map[string]sf.Value
	literals     map[string]sf.Value
	keys         []string
	required     []string
	make         func() any
}

func matchesLiterals(obj *sf.Object, lits map[string]sf.Value) bool {
	for key, want := range lits {
		if !sf.StrictEqual(obj.At(key), want) {
			return false
		}
	}
	return true
}

// exactMatch reports whether obj fits this member's declared shape: every
// literal matches, every required key is present and no undeclared key appears.
func (v unionVariant) exactMatch(obj *sf.Object) bool {
	if !matchesLiterals(obj, v.literals) {
		return false
	}
	for _, key := range v.required {
		if !obj.Has(key) {
			return false
		}
	}
	declared := map[string]bool{}
	for _, key := range v.keys {
		declared[key] = true
	}
	for _, key := range obj.Keys() {
		if !declared[key] {
			return false
		}
	}
	return true
}

func marshalUnion(v any) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	return json.Marshal(v)
}

// unmarshalUnion decodes b into a known variant (matched by its literal
// discriminants), a literal member, or — for an unknown variant of an open
// vocabulary — a lossless JSONValue.
func unmarshalUnion(b []byte, out *any, variants []unionVariant, literals []sf.Value) error {
	parsed, err := sf.ParseJSON(b)
	if err != nil {
		return err
	}
	for _, lit := range literals {
		if sf.StrictEqual(lit, parsed) {
			*out = parsed
			return nil
		}
	}
	if obj, ok := sf.AsObject(parsed); ok {
		// Several members may share the common discriminant (e.g. many
		// MessageSource members with kind "plan-mode"); prefer the most
		// specific member whose declared shape fits exactly, and otherwise
		// fall back to the first member matching the common discriminant.
		chosen := -1
		for i, variant := range variants {
			if variant.exactMatch(obj) && (chosen < 0 || len(variant.literals) > len(variants[chosen].literals)) {
				chosen = i
			}
		}
		if chosen < 0 {
			for i, variant := range variants {
				if matchesLiterals(obj, variant.discriminant) {
					chosen = i
					break
				}
			}
		}
		if chosen >= 0 {
			target := variants[chosen].make()
			dec := json.NewDecoder(bytes.NewReader(b))
			if err := dec.Decode(target); err != nil {
				return fmt.Errorf("union variant %T: %w", target, err)
			}
			*out = target
			return nil
		}
	}
	*out = JSONValue{V: parsed}
	return nil
}
