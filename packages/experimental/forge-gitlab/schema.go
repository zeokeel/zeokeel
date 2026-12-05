// Go-only (no DSH file): the record accessors that stand in for the zod
// schemas DSH validates every GitLab answer with. Each accessor mirrors one
// zod field: required fields must be present (a missing key fails, as zod
// reports it), nullable ones accept `null`, and optional ones also accept an
// absent key.

package forgegitlab

import "math"

// object is a decoded JSON object.
type object map[string]any

// asObject reads a decoded value that must be a JSON object.
func asObject(value any) (object, bool) {
	record, ok := value.(map[string]any)
	return object(record), ok
}

// has reports whether the object carries key at all.
func (o object) has(key string) bool {
	_, ok := o[key]
	return ok
}

// requiredString reads one `z.string()` field.
func (o object) requiredString(key string) (string, bool) {
	value, ok := o[key].(string)
	return value, ok
}

// nullableString reads one `z.string().nullable()` field.
func (o object) nullableString(key string) (*string, bool) {
	value, present := o[key]
	if !present {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	text, ok := value.(string)
	if !ok {
		return nil, false
	}
	return &text, true
}

// optionalString reads one `z.string().optional()` field; a null value also
// reads as absent, which is what the provider does with it.
func (o object) optionalString(key string) (*string, bool) {
	value, present := o[key]
	if !present || value == nil {
		return nil, true
	}
	text, ok := value.(string)
	if !ok {
		return nil, false
	}
	return &text, true
}

// nullableOptionalString reads `z.string().nullable().optional()`.
func (o object) nullableOptionalString(key string) (*string, bool) { return o.optionalString(key) }

// requiredBoolean reads one `z.boolean()` field.
func (o object) requiredBoolean(key string) (bool, bool) {
	value, ok := o[key].(bool)
	return value, ok
}

// optionalBoolean reads one `z.boolean().optional()` field.
func (o object) optionalBoolean(key string) (*bool, bool) {
	value, present := o[key]
	if !present || value == nil {
		return nil, true
	}
	flag, ok := value.(bool)
	if !ok {
		return nil, false
	}
	return &flag, true
}

// requiredInteger reads one `z.number()` field as a whole number.
func (o object) requiredInteger(key string) (int, bool) {
	value, ok := o[key].(float64)
	if !ok || math.Trunc(value) != value {
		return 0, false
	}
	return int(value), true
}

// nullableInteger reads one `z.number().nullable()` field.
func (o object) nullableInteger(key string) (*int, bool) {
	value, present := o[key]
	if !present {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	number, ok := value.(float64)
	if !ok || math.Trunc(number) != number {
		return nil, false
	}
	converted := int(number)
	return &converted, true
}

// optionalInteger reads one `z.number().optional()` field.
func (o object) optionalInteger(key string) (*int, bool) {
	value, present := o[key]
	if !present || value == nil {
		return nil, true
	}
	number, ok := value.(float64)
	if !ok || math.Trunc(number) != number {
		return nil, false
	}
	converted := int(number)
	return &converted, true
}

// requiredArray reads one `z.array(...)` field.
func (o object) requiredArray(key string) ([]any, bool) {
	value, ok := o[key].([]any)
	return value, ok
}

// nullableArray reads one `z.array(...).nullable()` field.
func (o object) nullableArray(key string) ([]any, bool, bool) {
	value, present := o[key]
	if !present {
		return nil, false, false
	}
	if value == nil {
		return nil, true, true
	}
	list, ok := value.([]any)
	if !ok {
		return nil, false, false
	}
	return list, true, true
}

// requiredObject reads one `z.object(...)` field.
func (o object) requiredObject(key string) (object, bool) {
	value, present := o[key]
	if !present {
		return nil, false
	}
	return asObject(value)
}

// nullableObject reads one `z.object(...).nullable()` field; the first result
// is nil for a null value.
func (o object) nullableObject(key string) (object, bool) {
	value, present := o[key]
	if !present {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	return asObject(value)
}

// record reads one `z.record(z.string(), z.unknown())` field: the first result
// is nil for a null value.
func (o object) record(key string) (map[string]any, bool, bool) {
	value, present := o[key]
	if !present {
		return nil, false, false
	}
	if value == nil {
		return nil, true, true
	}
	record, ok := value.(map[string]any)
	if !ok {
		return nil, false, false
	}
	return record, true, true
}
