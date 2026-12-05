// Port of DSH packages/experimental/cua/src/native-schema.ts.
//
// Build-time native admission metadata derived from the shared operation
// definitions.

package cua

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// NativeProtocolSchema is nativeProtocol's result: native field and enum
// tables and the complete wire schema.
type NativeProtocolSchema struct {
	// Fields maps each method to its admitted parameter names.
	Fields map[string]map[string]bool
	// Enums maps each method and parameter to its admitted string values.
	Enums map[string]map[string]map[string]bool
	// JSON is the generated request schema document (2-space indent and a
	// trailing newline).
	JSON string
	// Methods lists the methods in schema order.
	Methods []string
}

// ZodObject is a zod object schema declared with this package's protocol
// helpers (`z.object`), accepted by NativeProtocol as provider extensions.
type ZodObject = *zObjectSchema

// NativeProtocol derives native request schemas and admission fields from
// the shared operation definitions (DSH `nativeProtocol`). platformFields
// adds native protocol fields per method; privateOperations adds
// provider-only request schemas.
func NativeProtocol(platformFields map[string]ZodObject, privateOperations []ZodObject) (*NativeProtocolSchema, error) {
	resources := map[string]*zObjectSchema{}
	for _, name := range nativeResourceOrder {
		resources[name] = NativeResourceParameters[name]
	}
	for name, schema := range platformFields {
		resources[name] = schema
	}
	operations := make([]*zObjectSchema, 0, len(Request.options)+len(NativeOnlyOperations)+len(privateOperations))
	operations = append(operations, Request.options...)
	operations = append(operations, NativeOnlyOperations...)
	operations = append(operations, privateOperations...)
	result := &NativeProtocolSchema{Fields: map[string]map[string]bool{}, Enums: map[string]map[string]map[string]bool{}}
	schemas := make([]any, 0, len(operations))
	for _, operation := range operations {
		schema := toJSONSchema(operation)
		properties, err := schemaObject(schema, "properties")
		if err != nil {
			return nil, err
		}
		methodSchema, err := schemaObject(properties, "method")
		if err != nil {
			return nil, err
		}
		method, ok := methodSchema.values["const"].(string)
		if !ok {
			return nil, fmt.Errorf("CUA method must be one string literal")
		}
		paramsSchema, err := schemaObject(properties, "params")
		if err != nil {
			return nil, err
		}
		var native []*jsonObject
		for _, variant := range variants(paramsSchema) {
			relative, ok := variantProperty(variant, "relative")
			if !ok {
				native = append(native, variant)
				continue
			}
			if object, isObject := relative.(*jsonObject); !isObject || object.values["const"] != true {
				native = append(native, variant)
			}
		}
		var params *jsonObject
		if len(native) == 1 {
			params = native[0]
		} else {
			list := make([]any, len(native))
			for i, v := range native {
				list[i] = v
			}
			params = newObject("anyOf", list)
		}
		properties.Set("params", params)
		extension := resources[method]
		for _, variant := range variants(params) {
			if props, ok := variant.values["properties"].(*jsonObject); ok {
				props.Delete("relative")
			}
			if required, ok := variant.values["required"].([]any); ok {
				filtered := []any{}
				for _, name := range required {
					if name != "relative" {
						filtered = append(filtered, name)
					}
				}
				variant.Set("required", filtered)
			}
			if extension != nil {
				extra := toJSONSchema(extension)
				if variant.values["type"] != "object" {
					return nil, fmt.Errorf("Host fields require object parameters: %s", method)
				}
				props, _ := variant.values["properties"].(*jsonObject)
				if props == nil {
					props = &jsonObject{}
				}
				merged := props.Clone()
				if extraProps, ok := extra.values["properties"].(*jsonObject); ok {
					for _, k := range extraProps.Keys() {
						v, _ := extraProps.Get(k)
						merged.Set(k, v)
					}
				}
				variant.Set("properties", merged)
				seen := map[any]bool{}
				var required []any
				existing, _ := variant.values["required"].([]any)
				extraRequired, _ := extra.values["required"].([]any)
				for _, name := range append(append([]any{}, existing...), extraRequired...) {
					if !seen[name] {
						seen[name] = true
						required = append(required, name)
					}
				}
				if required == nil {
					required = []any{}
				}
				variant.Set("required", required)
			}
		}
		reordered := newObject("id", newObject("type", "string"))
		for _, k := range properties.Keys() {
			v, _ := properties.Get(k)
			reordered.Set(k, v)
		}
		schema.Set("properties", reordered)
		schema.Set("required", []any{"id", "method", "params"})
		if schema.Has("$defs") {
			schema.Set("$id", "urn:deepseek-harness:cua:request:"+method)
		}
		schema.Delete("$schema")
		names := map[string]bool{}
		values := map[string]map[string]bool{}
		for _, variant := range variants(params) {
			props, _ := variant.values["properties"].(*jsonObject)
			for _, name := range props.Keys() {
				names[name] = true
				raw, _ := props.Get(name)
				property, ok := raw.(*jsonObject)
				if !ok {
					return nil, fmt.Errorf("CUA protocol requires an object schema at this position")
				}
				item := property
				if property.values["type"] == "array" {
					if items, ok := property.values["items"].(*jsonObject); ok {
						item = items
					}
				}
				if allowed, ok := item.values["enum"].([]any); ok && len(allowed) > 0 {
					union := values[name]
					if union == nil {
						union = map[string]bool{}
						values[name] = union
					}
					for _, value := range allowed {
						if s, ok := value.(string); ok {
							union[s] = true
						}
					}
				}
			}
		}
		result.Fields[method] = names
		if len(values) > 0 {
			result.Enums[method] = values
		}
		result.Methods = append(result.Methods, method)
		schemas = append(schemas, schema)
	}
	document := newObject(
		"$schema", "https://json-schema.org/draft/2020-12/schema",
		"$comment", "Generated from the shared CUA operation schema. Do not edit.",
		"title", "dsh-cua native request",
		"description", "The Host resolves resource limits before dispatch. Private continuations are available only to the Host. App handles and snapshots belong to one helper; coordinates use window-local native units.",
		"oneOf", schemas,
	)
	var compact bytes.Buffer
	if err := writeJS(&compact, document); err != nil {
		return nil, err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	result.JSON = indented.String() + "\n"
	return result, nil
}

func schemaObject(schema *jsonObject, key string) (*jsonObject, error) {
	value, ok := schema.Get(key)
	if !ok {
		return nil, fmt.Errorf("CUA protocol requires an object schema at this position")
	}
	object, ok := value.(*jsonObject)
	if !ok {
		return nil, fmt.Errorf("CUA protocol requires an object schema at this position")
	}
	return object, nil
}

func variantProperty(variant *jsonObject, name string) (any, bool) {
	props, ok := variant.values["properties"].(*jsonObject)
	if !ok {
		return nil, false
	}
	return props.Get(name)
}

func variants(schema *jsonObject) []*jsonObject {
	for _, key := range []string{"anyOf", "oneOf"} {
		if list, ok := schema.values[key].([]any); ok {
			out := make([]*jsonObject, 0, len(list))
			for _, item := range list {
				if object, ok := item.(*jsonObject); ok {
					out = append(out, object)
				}
			}
			return out
		}
	}
	return []*jsonObject{schema}
}
