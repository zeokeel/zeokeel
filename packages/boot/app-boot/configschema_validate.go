// The JSON Schema validator the projector uses for ONE question: does a
// literal default satisfy the projected core schema? DSH runs Ajv over the
// same value (`validator.validate(core, fallback.value)`), configured with
// `strict: false, validateFormats: false`.
//
// Only the keywords the projector can emit are implemented; every keyword it
// never emits is ignored, which matches Ajv's behaviour for annotations.

package appboot

import (
	"math"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/session/session-format"
)

// validateJSONSchema reports whether instance is valid against schema, a
// boolean or an object-form JSON Schema.
func validateJSONSchema(schema sessionformat.Value, instance sessionformat.Value) bool {
	switch typed := schema.(type) {
	case bool:
		return typed
	case *sessionformat.Object:
		return validateSchemaObject(typed, instance)
	}
	return true
}

func validateSchemaObject(schema *sessionformat.Object, instance sessionformat.Value) bool {
	if raw, ok := schema.Get("type"); ok {
		if !matchesType(raw, instance) {
			return false
		}
	}
	if pattern, ok := schema.Get("pattern"); ok {
		text, isString := instance.(string)
		source, isSource := pattern.(string)
		if isString && isSource {
			compiled, err := regexp.Compile(source)
			if err != nil || !compiled.MatchString(text) {
				return false
			}
		}
	}
	if minimum, ok := schema.Get("minimum"); ok {
		number, isNumber := asNumber(instance)
		limit, isLimit := asNumber(minimum)
		if isNumber && isLimit && number < limit {
			return false
		}
	}
	if maximum, ok := schema.Get("maximum"); ok {
		number, isNumber := asNumber(instance)
		limit, isLimit := asNumber(maximum)
		if isNumber && isLimit && number > limit {
			return false
		}
	}
	if multiple, ok := schema.Get("multipleOf"); ok {
		number, isNumber := asNumber(instance)
		divisor, isDivisor := asNumber(multiple)
		if isNumber && isDivisor && divisor != 0 {
			quotient := number / divisor
			if math.Abs(quotient-math.Round(quotient)) > 1e-9 {
				return false
			}
		}
	}
	if text, ok := instance.(string); ok {
		if minimum, ok := schema.Get("minLength"); ok {
			if limit, isLimit := asNumber(minimum); isLimit && float64(len(text)) < limit {
				return false
			}
		}
		if maximum, ok := schema.Get("maxLength"); ok {
			if limit, isLimit := asNumber(maximum); isLimit && float64(len(text)) > limit {
				return false
			}
		}
	}
	if items, ok := instance.([]sessionformat.Value); ok {
		if minimum, ok := schema.Get("minItems"); ok {
			if limit, isLimit := asNumber(minimum); isLimit && float64(len(items)) < limit {
				return false
			}
		}
		if maximum, ok := schema.Get("maxItems"); ok {
			if limit, isLimit := asNumber(maximum); isLimit && float64(len(items)) > limit {
				return false
			}
		}
		if prefix, ok := valueAt(schema, "prefixItems"); ok {
			if prefixItems, isItems := prefix.([]sessionformat.Value); isItems {
				for index, item := range prefixItems {
					if index >= len(items) {
						break
					}
					if !validateJSONSchema(item, items[index]) {
						return false
					}
				}
			}
		}
		if itemSchema, ok := schema.Get("items"); ok {
			start := 0
			if prefix, ok := valueAt(schema, "prefixItems"); ok {
				if prefixItems, isItems := prefix.([]sessionformat.Value); isItems {
					start = len(prefixItems)
				}
			}
			for index := start; index < len(items); index++ {
				if !validateJSONSchema(itemSchema, items[index]) {
					return false
				}
			}
		}
	}
	if object, ok := instance.(*sessionformat.Object); ok {
		if required, ok := valueAt(schema, "required"); ok {
			if names, isNames := required.([]sessionformat.Value); isNames {
				for _, name := range names {
					text, _ := name.(string)
					if !object.Has(text) {
						return false
					}
				}
			}
		}
		if properties, ok := valueAt(schema, "properties"); ok {
			if fields, isFields := properties.(*sessionformat.Object); isFields {
				for _, key := range fields.Keys() {
					fieldSchema, _ := fields.Get(key)
					value, present := object.Get(key)
					if !present {
						continue
					}
					if !validateJSONSchema(fieldSchema, value) {
						return false
					}
				}
			}
		}
		if patterns, ok := valueAt(schema, "patternProperties"); ok {
			if fields, isFields := patterns.(*sessionformat.Object); isFields {
				for _, source := range fields.Keys() {
					compiled, err := regexp.Compile(source)
					if err != nil {
						continue
					}
					fieldSchema, _ := fields.Get(source)
					for _, key := range object.Keys() {
						if !compiled.MatchString(key) {
							continue
						}
						value, _ := object.Get(key)
						if !validateJSONSchema(fieldSchema, value) {
							return false
						}
					}
				}
			}
		}
		if additional, ok := schema.Get("additionalProperties"); ok {
			declared := map[string]bool{}
			if properties, ok := valueAt(schema, "properties"); ok {
				if fields, isFields := properties.(*sessionformat.Object); isFields {
					for _, key := range fields.Keys() {
						declared[key] = true
					}
				}
			}
			patterns := []*regexp.Regexp{}
			if patternProperties, ok := valueAt(schema, "patternProperties"); ok {
				if fields, isFields := patternProperties.(*sessionformat.Object); isFields {
					for _, source := range fields.Keys() {
						if compiled, err := regexp.Compile(source); err == nil {
							patterns = append(patterns, compiled)
						}
					}
				}
			}
			for _, key := range object.Keys() {
				if declared[key] {
					continue
				}
				matched := false
				for _, pattern := range patterns {
					if pattern.MatchString(key) {
						matched = true
						break
					}
				}
				if matched {
					continue
				}
				value, _ := object.Get(key)
				if !validateJSONSchema(additional, value) {
					return false
				}
			}
		}
		if names, ok := schema.Get("propertyNames"); ok {
			for _, key := range object.Keys() {
				if !validateJSONSchema(names, key) {
					return false
				}
			}
		}
	}
	if constant, ok := schema.Get("const"); ok {
		if !deepEqualJSON(constant, instance) {
			return false
		}
	}
	if values, ok := valueAt(schema, "enum"); ok {
		if options, isOptions := values.([]sessionformat.Value); isOptions {
			matched := false
			for _, option := range options {
				if deepEqualJSON(option, instance) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
	}
	if branches, ok := valueAt(schema, "allOf"); ok {
		if options, isOptions := branches.([]sessionformat.Value); isOptions {
			for _, option := range options {
				if !validateJSONSchema(option, instance) {
					return false
				}
			}
		}
	}
	if branches, ok := valueAt(schema, "anyOf"); ok {
		if options, isOptions := branches.([]sessionformat.Value); isOptions {
			matched := false
			for _, option := range options {
				if validateJSONSchema(option, instance) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
	}
	if negated, ok := schema.Get("not"); ok {
		if validateJSONSchema(negated, instance) {
			return false
		}
	}
	return true
}

// matchesType implements the `type` keyword for a string or a list of strings.
func matchesType(schema sessionformat.Value, instance sessionformat.Value) bool {
	switch typed := schema.(type) {
	case string:
		return typeMatches(typed, instance)
	case []sessionformat.Value:
		for _, option := range typed {
			if name, ok := option.(string); ok && typeMatches(name, instance) {
				return true
			}
		}
		return false
	}
	return true
}

func typeMatches(name string, instance sessionformat.Value) bool {
	switch name {
	case "null":
		return instance == nil
	case "boolean":
		_, ok := instance.(bool)
		return ok
	case "string":
		_, ok := instance.(string)
		return ok
	case "number":
		_, ok := instance.(float64)
		return ok
	case "integer":
		number, ok := instance.(float64)
		return ok && number == math.Trunc(number) && !math.IsInf(number, 0)
	case "array":
		_, ok := instance.([]sessionformat.Value)
		return ok
	case "object":
		_, ok := instance.(*sessionformat.Object)
		return ok
	}
	return false
}

func asNumber(value sessionformat.Value) (float64, bool) {
	number, ok := value.(float64)
	return number, ok
}

// schemaTypeNames reads a schema's `type` keyword as a name list.
func schemaTypeNames(schema sessionformat.Value) []string {
	switch typed := valueOf(schema).(type) {
	case string:
		return []string{typed}
	case []sessionformat.Value:
		out := make([]string, 0, len(typed))
		for _, option := range typed {
			if name, ok := option.(string); ok {
				out = append(out, name)
			}
		}
		return out
	}
	return nil
}

func valueOf(value sessionformat.Value) sessionformat.Value { return value }

// hasTypeName reports whether a schema's `type` list contains name.
func hasTypeName(schema *sessionformat.Object, name string) bool {
	raw, ok := schema.Get("type")
	if !ok {
		return false
	}
	for _, candidate := range schemaTypeNames(raw) {
		if candidate == name {
			return true
		}
	}
	return false
}

// isNullOnlySchema reports the `{ type: "null" }` shape.
func isNullOnlySchema(schema sessionformat.Value) bool {
	object, ok := objectValue(schema)
	if !ok || object.Len() != 1 {
		return false
	}
	raw, ok := object.Get("type")
	return ok && strings.Join(schemaTypeNames(raw), ",") == "null"
}
