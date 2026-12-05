// Port of DSH packages/core/tools/src/json-schema.ts.
//
// Enforced JSON Schema subset shared by tool outputs, generated PTC mode
// types, subagents, and workflows. The subset accepts any JSON root, an
// annotation-only schema for unconstrained JSON, one scalar `type`, object
// `properties`/`required`/boolean `additionalProperties`, array `items`,
// type-correct scalar `enum`/`const`, and exact-one `oneOf`.
//
// Unsupported or misplaced keywords reject rather than being accepted without
// enforcement. Consumers that require an object root apply
// AssertObjectJsonSchema before accepting input.

package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/util/values"
)

// JsonSchemaType is one single-type keyword accepted by the enforced subset.
type JsonSchemaType = string

// The schema types, in DSH SCHEMA_TYPES order.
const (
	SchemaObject  JsonSchemaType = "object"
	SchemaArray   JsonSchemaType = "array"
	SchemaString  JsonSchemaType = "string"
	SchemaNumber  JsonSchemaType = "number"
	SchemaInteger JsonSchemaType = "integer"
	SchemaBoolean JsonSchemaType = "boolean"
	SchemaNull    JsonSchemaType = "null"
)

var schemaTypes = []JsonSchemaType{SchemaObject, SchemaArray, SchemaString, SchemaNumber, SchemaInteger, SchemaBoolean, SchemaNull}

// SchemaProperty is one named property schema; JsonSchemaNode.Properties
// keeps them in declaration order.
type SchemaProperty struct {
	Name   string
	Schema *JsonSchemaNode
}

// JsonSchemaNode is one raw JSON Schema node in the enforced subset. Absent
// keywords are zero: "" Type, nil slices and pointers, HasConst false. A
// present but empty `properties`/`required`/`enum` is a non-nil empty slice.
// AssertSupportedJsonSchema rejects invalid combinations before a caller
// treats a node as trusted.
type JsonSchemaNode struct {
	// Type is the single scalar type; "" with no OneOf accepts any JSON value.
	Type JsonSchemaType
	// OneOf requires exactly one branch to validate (at least two branches).
	OneOf []*JsonSchemaNode
	// Properties are the nested property schemas (`type: 'object'` only).
	Properties []SchemaProperty
	// Required names properties that must be present.
	Required []string
	// AdditionalProperties false rejects undeclared keys; nil/true is open.
	AdditionalProperties *bool
	// Items is the array item schema (`type: 'array'` only).
	Items *JsonSchemaNode
	// Enum lists the allowed scalar values (string, float64, bool, nil).
	Enum []any
	// Const is the single allowed scalar when HasConst.
	Const    any
	HasConst bool
	// Description and Title are annotations (nil = absent).
	Description *string
	Title       *string
	// Default and Examples are lossless JSON annotations (nil = absent).
	Default  json.RawMessage
	Examples json.RawMessage

	// order is the source key order of a node read from raw JSON; nil
	// writes DSH's compiled key order.
	order []string
}

// ObjectJsonSchema is a consumer-constrained object-rooted schema.
type ObjectJsonSchema = JsonSchemaNode

// Property returns the schema of one declared property, or nil.
func (n *JsonSchemaNode) Property(name string) *JsonSchemaNode {
	for _, property := range n.Properties {
		if property.Name == name {
			return property.Schema
		}
	}
	return nil
}

func (n *JsonSchemaNode) hasProperty(name string) bool {
	for _, property := range n.Properties {
		if property.Name == name {
			return true
		}
	}
	return false
}

// canonicalSchemaKeys is the key order DSH's author-schema compiler produces.
var canonicalSchemaKeys = []string{"type", "oneOf", "description", "title", "default", "examples", "additionalProperties", "properties", "required", "items", "enum", "const"}

func (n *JsonSchemaNode) present(key string) bool {
	switch key {
	case "type":
		return n.Type != ""
	case "oneOf":
		return n.OneOf != nil
	case "description":
		return n.Description != nil
	case "title":
		return n.Title != nil
	case "default":
		return n.Default != nil
	case "examples":
		return n.Examples != nil
	case "additionalProperties":
		return n.AdditionalProperties != nil
	case "properties":
		return n.Properties != nil
	case "required":
		return n.Required != nil
	case "items":
		return n.Items != nil
	case "enum":
		return n.Enum != nil
	case "const":
		return n.HasConst
	}
	return false
}

// MarshalJSON writes the node: a node read from raw JSON keeps its source
// key order, a compiled or hand-built node uses DSH's compiled order.
func (n *JsonSchemaNode) MarshalJSON() ([]byte, error) {
	if n == nil {
		return []byte("null"), nil
	}
	keys := n.order
	if keys == nil {
		keys = canonicalSchemaKeys
	}
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	first := true
	for _, key := range keys {
		if !n.present(key) {
			continue
		}
		if !first {
			buffer.WriteByte(',')
		}
		first = false
		encodedKey, _ := marshalJSON(key)
		buffer.Write(encodedKey)
		buffer.WriteByte(':')
		var value any
		switch key {
		case "type":
			value = n.Type
		case "oneOf":
			value = n.OneOf
		case "description":
			value = *n.Description
		case "title":
			value = *n.Title
		case "default":
			value = n.Default
		case "examples":
			value = n.Examples
		case "additionalProperties":
			value = *n.AdditionalProperties
		case "properties":
			buffer.WriteByte('{')
			for index, property := range n.Properties {
				if index > 0 {
					buffer.WriteByte(',')
				}
				encodedName, _ := marshalJSON(property.Name)
				buffer.Write(encodedName)
				buffer.WriteByte(':')
				encoded, err := property.Schema.MarshalJSON()
				if err != nil {
					return nil, err
				}
				buffer.Write(encoded)
			}
			buffer.WriteByte('}')
			continue
		case "required":
			value = n.Required
		case "items":
			value = n.Items
		case "enum":
			value = n.Enum
		case "const":
			value = n.Const
		}
		encoded, err := marshalJSON(value)
		if err != nil {
			return nil, err
		}
		buffer.Write(encoded)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

// UnmarshalJSON reads a raw schema and asserts the enforced subset.
func (n *JsonSchemaNode) UnmarshalJSON(raw []byte) error {
	node, err := AssertSupportedJsonSchema(json.RawMessage(raw))
	if err != nil {
		return err
	}
	*n = *node
	return nil
}

// JsonSchemaError is thrown when a raw schema falls outside the enforced
// subset. Violations lists every offending path.
type JsonSchemaError struct {
	*dsherror.HarnessError
	Violations []string
}

// NewJsonSchemaError builds the error for the given violations.
func NewJsonSchemaError(violations []string) *JsonSchemaError {
	return &JsonSchemaError{
		HarnessError: dsherror.Named("JsonSchemaError", "unsupported JSON schema: "+strings.Join(violations, "; "), "UNSUPPORTED_SCHEMA", nil),
		Violations:   violations,
	}
}

var constraintKeywords = map[string]bool{
	"type": true, "oneOf": true, "properties": true, "required": true,
	"additionalProperties": true, "items": true, "enum": true, "const": true,
}

var annotationKeywords = map[string]bool{"description": true, "title": true, "default": true, "examples": true}

// oneOfSiblingKeywords are invalid beside `oneOf`.
var oneOfSiblingKeywords = []string{"properties", "required", "additionalProperties", "items", "enum", "const"}

// scalarMatches is whether a scalar is valid for one declared scalar type.
func scalarMatches(schemaType JsonSchemaType, value any) bool {
	switch schemaType {
	case SchemaString:
		_, ok := value.(string)
		return ok
	case SchemaNumber:
		_, ok := isLosslessNumber(value)
		return ok
	case SchemaInteger:
		number, ok := isLosslessNumber(value)
		return ok && number == math.Trunc(number)
	case SchemaBoolean:
		_, ok := value.(bool)
		return ok
	case SchemaNull:
		return value == nil
	}
	values.AssertNever(schemaType, "JsonSchemaType")
	return false
}

var allowedFor = []struct {
	key   string
	types []JsonSchemaType
}{
	{"properties", []JsonSchemaType{SchemaObject}},
	{"required", []JsonSchemaType{SchemaObject}},
	{"additionalProperties", []JsonSchemaType{SchemaObject}},
	{"items", []JsonSchemaType{SchemaArray}},
	{"enum", []JsonSchemaType{SchemaString, SchemaNumber, SchemaInteger, SchemaBoolean, SchemaNull}},
	{"const", []JsonSchemaType{SchemaString, SchemaNumber, SchemaInteger, SchemaBoolean, SchemaNull}},
}

// checkSchemaNode collects every violation of one raw schema tree.
func checkSchemaNode(node any, path string, violations *[]string) {
	object, ok := node.(*jsonObject)
	if !ok || object == nil {
		*violations = append(*violations, path+" must be a schema object")
		return
	}
	for _, key := range object.keys {
		if constraintKeywords[key] {
			continue
		}
		if annotationKeywords[key] {
			if !isLosslessTree(object.values[key]) {
				*violations = append(*violations, fmt.Sprintf("%s.%s annotation must be lossless JSON data", path, key))
			}
			continue
		}
		*violations = append(*violations, fmt.Sprintf("%s.%s is not a supported keyword (subset: type/oneOf/properties/required/additionalProperties/items/enum/const + annotations)", path, key))
	}
	if description, ok := object.get("description"); ok {
		if _, isString := description.(string); !isString {
			*violations = append(*violations, path+".description must be a string")
		}
	}
	if title, ok := object.get("title"); ok {
		if _, isString := title.(string); !isString {
			*violations = append(*violations, path+".title must be a string")
		}
	}

	hasType := object.has("type")
	hasOneOf := object.has("oneOf")
	if hasType && hasOneOf {
		*violations = append(*violations, path+" cannot declare both type and oneOf")
		return
	}
	if !hasType && !hasOneOf {
		for _, key := range oneOfSiblingKeywords {
			if object.has(key) {
				*violations = append(*violations, fmt.Sprintf("%s.%s requires type or oneOf", path, key))
			}
		}
		return
	}

	if hasOneOf {
		oneOf, isArray := object.values["oneOf"].([]any)
		if !isArray || len(oneOf) < 2 {
			*violations = append(*violations, path+".oneOf must be an array of at least two schemas")
		} else {
			for index, branch := range oneOf {
				checkSchemaNode(branch, fmt.Sprintf("%s.oneOf[%d]", path, index), violations)
			}
		}
		for _, key := range oneOfSiblingKeywords {
			if object.has(key) {
				*violations = append(*violations, fmt.Sprintf("%s.%s is not supported beside oneOf", path, key))
			}
		}
		return
	}

	rawType := object.values["type"]
	schemaType, isString := rawType.(string)
	if !isString || !slices.Contains(schemaTypes, schemaType) {
		if _, isArray := rawType.([]any); isArray {
			*violations = append(*violations, path+".type must be a single type string (type arrays are not supported)")
		} else {
			*violations = append(*violations, path+".type must be one of "+strings.Join(schemaTypes, "/"))
		}
		return
	}
	for _, rule := range allowedFor {
		if object.has(rule.key) && !slices.Contains(rule.types, schemaType) {
			*violations = append(*violations, fmt.Sprintf("%s.%s is not supported on type %q", path, rule.key, schemaType))
		}
	}

	switch schemaType {
	case SchemaObject:
		properties, hasProperties := object.get("properties")
		if hasProperties {
			record, isRecord := properties.(*jsonObject)
			if !isRecord {
				*violations = append(*violations, path+".properties must be an object of schemas")
			} else {
				for _, key := range record.keys {
					checkSchemaNode(record.values[key], fmt.Sprintf("%s.properties.%s", path, key), violations)
				}
			}
		}
		if required, hasRequired := object.get("required"); hasRequired {
			names, isArray := required.([]any)
			valid := isArray
			if isArray {
				for _, entry := range names {
					if _, isString := entry.(string); !isString {
						valid = false
					}
				}
			}
			if !valid {
				*violations = append(*violations, path+".required must be an array of strings")
			} else {
				declared, _ := properties.(*jsonObject)
				for _, entry := range names {
					key := entry.(string)
					if declared == nil || !declared.has(key) {
						*violations = append(*violations, fmt.Sprintf("%s.required names %q which is not in properties", path, key))
					}
				}
			}
		}
		if additional, has := object.get("additionalProperties"); has {
			if _, isBool := additional.(bool); !isBool {
				*violations = append(*violations, path+".additionalProperties must be a boolean")
			}
		}
	case SchemaArray:
		if items, has := object.get("items"); has {
			checkSchemaNode(items, path+".items", violations)
		}
	default:
		allowed, hasEnum := object.get("enum")
		enumList, isArray := allowed.([]any)
		enumValid := isArray && len(enumList) > 0
		if enumValid {
			for _, entry := range enumList {
				if !scalarMatches(schemaType, entry) {
					enumValid = false
				}
			}
		}
		if hasEnum && !enumValid {
			*violations = append(*violations, fmt.Sprintf("%s.enum must be a non-empty array of %s values", path, schemaType))
		}
		if declared, hasConst := object.get("const"); hasConst {
			if !scalarMatches(schemaType, declared) {
				*violations = append(*violations, fmt.Sprintf("%s.const must be a %s value", path, schemaType))
			} else if enumValid && !slices.ContainsFunc(enumList, func(entry any) bool { return scalarEqual(entry, declared) }) {
				*violations = append(*violations, fmt.Sprintf("%s.const must be one of %s.enum when both are declared", path, path))
			}
		}
	}
}

// scalarEqual compares two JSON scalars (numbers by value).
func scalarEqual(a, b any) bool {
	if isNumberValue(a) || isNumberValue(b) {
		left, leftOK := isLosslessNumber(a)
		right, rightOK := isLosslessNumber(b)
		return leftOK && rightOK && left == right
	}
	return a == b
}

// normalizeScalar turns a decoded number into float64.
func normalizeScalar(value any) any {
	if number, ok := isLosslessNumber(value); ok {
		return number
	}
	return value
}

// nodeFromTree builds a node from a schema tree that passed checkSchemaNode.
func nodeFromTree(tree any) *JsonSchemaNode {
	object := tree.(*jsonObject)
	node := &JsonSchemaNode{order: slices.Clone(object.keys)}
	for _, key := range object.keys {
		value := object.values[key]
		switch key {
		case "type":
			node.Type, _ = value.(string)
		case "oneOf":
			branches := value.([]any)
			node.OneOf = make([]*JsonSchemaNode, len(branches))
			for index, branch := range branches {
				node.OneOf[index] = nodeFromTree(branch)
			}
		case "properties":
			record := value.(*jsonObject)
			node.Properties = make([]SchemaProperty, 0, len(record.keys))
			for _, name := range record.keys {
				node.Properties = append(node.Properties, SchemaProperty{Name: name, Schema: nodeFromTree(record.values[name])})
			}
		case "required":
			entries := value.([]any)
			node.Required = make([]string, len(entries))
			for index, entry := range entries {
				node.Required[index] = entry.(string)
			}
		case "additionalProperties":
			flag := value.(bool)
			node.AdditionalProperties = &flag
		case "items":
			node.Items = nodeFromTree(value)
		case "enum":
			entries := value.([]any)
			node.Enum = make([]any, len(entries))
			for index, entry := range entries {
				node.Enum[index] = normalizeScalar(entry)
			}
		case "const":
			node.Const = normalizeScalar(value)
			node.HasConst = true
		case "description":
			text := value.(string)
			node.Description = &text
		case "title":
			text := value.(string)
			node.Title = &text
		case "default":
			node.Default = treeToJSON(value)
		case "examples":
			node.Examples = treeToJSON(value)
		}
	}
	return node
}

// schemaTree reads any supported schema carrier: a *JsonSchemaNode is
// re-encoded so a hand-built node is checked like raw input.
func schemaTree(schema any) (any, bool) {
	if node, ok := schema.(*JsonSchemaNode); ok {
		if node == nil {
			return nil, true
		}
		encoded, err := node.MarshalJSON()
		if err != nil {
			return nil, false
		}
		tree, err := decodeOrdered(encoded)
		return tree, err == nil
	}
	return toOrderedTree(schema)
}

// AssertSupportedJsonSchema asserts that an arbitrary raw schema
// (json.RawMessage, *JsonSchemaNode, or plain Go JSON shapes) uses only the
// enforced subset, returning the trusted node. Annotation-only schemas are
// accepted as the standard unconstrained-JSON form.
func AssertSupportedJsonSchema(schema any) (*JsonSchemaNode, error) {
	tree, ok := schemaTree(schema)
	violations := []string{}
	if !ok {
		violations = append(violations, "schema must be a schema object")
	} else {
		checkSchemaNode(tree, "schema", &violations)
	}
	if len(violations) > 0 {
		return nil, NewJsonSchemaError(violations)
	}
	return nodeFromTree(tree), nil
}

// AssertObjectJsonSchema asserts the enforced subset plus the object-root
// constraint retained by subagent and workflow structured outputs.
func AssertObjectJsonSchema(schema any) (*ObjectJsonSchema, error) {
	tree, ok := schemaTree(schema)
	violations := []string{}
	if !ok {
		violations = append(violations, "schema must be a schema object")
	} else {
		checkSchemaNode(tree, "schema", &violations)
	}
	if len(violations) == 0 {
		object, _ := tree.(*jsonObject)
		if rawType, has := object.get("type"); !has || rawType != SchemaObject {
			violations = append(violations, `schema.type must be "object" (structured output is object-rooted)`)
		}
	}
	if len(violations) > 0 {
		return nil, NewJsonSchemaError(violations)
	}
	return nodeFromTree(tree), nil
}

// diagnosticPath is the root-aware path for the parameter validator's empty
// sentinel.
func diagnosticPath(path string) string {
	if path == "" {
		return "arguments"
	}
	return path
}

// propertyPath appends one object property without a leading dot at an
// implicit root.
func propertyPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func losslessValueViolation(path string) []string {
	return []string{fmt.Sprintf("%q must be a lossless JSON value", diagnosticPath(path))}
}

func checkScalarValue(node *JsonSchemaNode, value any, path string) []string {
	if node.Enum != nil && !slices.ContainsFunc(node.Enum, func(entry any) bool { return scalarEqual(entry, value) }) {
		return []string{fmt.Sprintf("%q must be one of %s", diagnosticPath(path), jsonText(node.Enum))}
	}
	if node.HasConst && !scalarEqual(node.Const, value) {
		return []string{fmt.Sprintf("%q must be %s", diagnosticPath(path), jsonText(node.Const))}
	}
	return nil
}

// checkValue validates one trusted schema/value-tree pair.
func checkValue(node *JsonSchemaNode, value any, path string) []string {
	if node.OneOf != nil {
		matches := 0
		for _, branch := range node.OneOf {
			if len(checkValue(branch, value, path)) == 0 {
				matches++
			}
		}
		if matches == 1 {
			return nil
		}
		return []string{fmt.Sprintf("%q must match exactly one oneOf branch (matched %d)", diagnosticPath(path), matches)}
	}
	switch node.Type {
	case "":
		if isLosslessTree(value) {
			return nil
		}
		return losslessValueViolation(path)
	case SchemaObject:
		object, ok := value.(*jsonObject)
		if !ok || object == nil {
			return []string{fmt.Sprintf("%q must be an object", diagnosticPath(path))}
		}
		var violations []string
		for _, key := range node.Required {
			if !object.has(key) {
				violations = append(violations, fmt.Sprintf("missing required property %q", propertyPath(path, key)))
			}
		}
		for _, property := range node.Properties {
			child, present := object.get(property.Name)
			if !present {
				continue
			}
			violations = append(violations, checkValue(property.Schema, child, propertyPath(path, property.Name))...)
		}
		if node.AdditionalProperties != nil && !*node.AdditionalProperties {
			for _, key := range object.keys {
				if !node.hasProperty(key) {
					violations = append(violations, fmt.Sprintf("%q is not a declared property (additionalProperties: false)", propertyPath(path, key)))
				}
			}
		}
		if len(violations) > 0 {
			return violations
		}
		if !isLosslessTree(object) {
			return []string{fmt.Sprintf("%q must be a lossless JSON object", diagnosticPath(path))}
		}
		return nil
	case SchemaArray:
		array, ok := value.([]any)
		if !ok {
			return []string{fmt.Sprintf("%q must be an array", diagnosticPath(path))}
		}
		var violations []string
		if node.Items != nil {
			for index, entry := range array {
				violations = append(violations, checkValue(node.Items, entry, fmt.Sprintf("%s[%d]", path, index))...)
			}
		}
		if len(violations) > 0 {
			return violations
		}
		if !isLosslessTree(array) {
			return []string{fmt.Sprintf("%q must be a dense lossless JSON array", diagnosticPath(path))}
		}
		return nil
	case SchemaString:
		if _, ok := value.(string); !ok {
			return []string{fmt.Sprintf("%q must be a string", diagnosticPath(path))}
		}
		return checkScalarValue(node, value, path)
	case SchemaNumber:
		if !isNumberValue(value) {
			return []string{fmt.Sprintf("%q must be a number", diagnosticPath(path))}
		}
		if _, ok := isLosslessNumber(value); !ok {
			return []string{fmt.Sprintf("%q must be a finite JSON number", diagnosticPath(path))}
		}
		return checkScalarValue(node, value, path)
	case SchemaInteger:
		number, ok := isLosslessNumber(value)
		if !ok || number != math.Trunc(number) {
			return []string{fmt.Sprintf("%q must be an integer", diagnosticPath(path))}
		}
		return checkScalarValue(node, value, path)
	case SchemaBoolean:
		if _, ok := value.(bool); !ok {
			return []string{fmt.Sprintf("%q must be a boolean", diagnosticPath(path))}
		}
		return checkScalarValue(node, value, path)
	case SchemaNull:
		if value != nil {
			return []string{fmt.Sprintf("%q must be null", diagnosticPath(path))}
		}
		return checkScalarValue(node, value, path)
	}
	values.AssertNever(node.Type, "JsonSchemaType")
	return nil
}

// ValidateJsonSchemaValue validates a candidate value against an asserted
// schema. It is total for arbitrary values: raw JSON (json.RawMessage /
// []byte) is decoded in key order, plain Go JSON shapes are walked, other
// Go values are encoded first. path is the root label ("value" in DSH's
// default; "" for the implicit parameter root). Returns every violation in
// walk order; empty means valid.
func ValidateJsonSchemaValue(schema *JsonSchemaNode, value any, path string) []string {
	tree, ok := toOrderedTree(value)
	if !ok {
		if schema.Type == "" && schema.OneOf == nil {
			return losslessValueViolation(path)
		}
		// An unreadable value is not of any declared type.
		tree = unreadableValue{}
	}
	violations := checkValue(schema, tree, path)
	if violations == nil {
		return []string{}
	}
	return violations
}

// unreadableValue stands for a Go value with no JSON reading; it matches no
// schema type.
type unreadableValue struct{}
