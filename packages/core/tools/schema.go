// Port of DSH packages/core/tools/src/schema.ts.
//
// Unified JSON-value schema DSL, compilation, and tool definition helpers.
// TypeScript's compile-time inference (InferArgs/InferValue) becomes Go
// generics: DefineTool decodes validated arguments into A and canonical
// values into V with encoding/json.

package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ValueSchemaSpec is one author-facing schema for any lossless JSON value
// root (DSH `ValueSchemaSpec` union). Exactly one form applies:
//
//   - Type "string" | "number" | "integer" | "boolean" | "null": Enum/Const
//   - Type "array": Items (nil accepts any JSON item)
//   - Type "object": Properties (nil = absent), AdditionalProperties (required)
//   - Type "json": author-only unconstrained JSON
//   - OneOf (at least two branches) with Type ""
//
// Annotations: Description and Title ("" = absent), Default and Examples
// (nil = absent; lossless JSON). Required marks a parameter property.
type ValueSchemaSpec struct {
	Type        string
	Description string
	Title       string
	Default     any
	Examples    any
	// Enum lists scalar literals of the node's type (nil = absent).
	Enum []any
	// Const is the single allowed literal (nil = absent; use HasConst for a
	// literal null).
	Const    any
	HasConst bool
	Items    *ValueSchemaSpec
	// Properties of an object node (nil = absent; an empty non-nil spec
	// declares `properties: {}`).
	Properties ParameterSchemaSpec
	// AdditionalProperties is mandatory on an object node.
	AdditionalProperties *bool
	OneOf                []ValueSchemaSpec
	// Required marks a parameter property `required: true`.
	Required bool
}

// ParameterProperty is one named, optionally required parameter property.
type ParameterProperty struct {
	Name   string
	Schema ValueSchemaSpec
}

// ParameterSchemaSpec is the tool parameter schema: an implicit open object
// root whose properties keep declaration order. Requiredness is the
// per-property Required flag.
type ParameterSchemaSpec []ParameterProperty

// Prop builds one ParameterProperty.
func Prop(name string, schema ValueSchemaSpec) ParameterProperty {
	return ParameterProperty{Name: name, Schema: schema}
}

// Bool returns a pointer to b (for AdditionalProperties).
func Bool(b bool) *bool { return &b }

// Closed and Open are the two object opennesses.
var (
	Closed = Bool(false)
	Open   = Bool(true)
)

// authorError is one author-schema violation through the shared schema error.
func authorError(message string) error {
	return NewJsonSchemaError([]string{message})
}

// copyAnnotations copies annotation fields onto a compiled node.
func copyAnnotations(source *ValueSchemaSpec, target *JsonSchemaNode, path string) error {
	if source.Description != "" {
		text := source.Description
		target.Description = &text
	}
	if source.Title != "" {
		text := source.Title
		target.Title = &text
	}
	if source.Default != nil {
		raw, err := snapshotJSON(source.Default)
		if err != nil {
			return authorError(path + ".default annotation must be lossless JSON data")
		}
		target.Default = raw
	}
	if source.Examples != nil {
		raw, err := snapshotJSON(source.Examples)
		if err != nil {
			return authorError(path + ".examples annotation must be lossless JSON data")
		}
		target.Examples = raw
	}
	return nil
}

// compiler tracks the specs on the current path to reject cycles.
type compiler struct {
	seen map[any]bool
}

func (c *compiler) enter(key any, path string) error {
	if c.seen[key] {
		return authorError(path + " is circular")
	}
	c.seen[key] = true
	return nil
}

func (c *compiler) compilePropertyMap(spec ParameterSchemaSpec, path string) ([]SchemaProperty, []string, error) {
	properties := make([]SchemaProperty, 0, len(spec))
	var required []string
	names := map[string]bool{}
	for _, property := range spec {
		propertyPathText := path + "." + property.Name
		if names[property.Name] {
			return nil, nil, authorError(propertyPathText + " is declared twice")
		}
		names[property.Name] = true
		if property.Schema.Required {
			required = append(required, property.Name)
		}
		schema := property.Schema
		node, err := c.compileValue(&schema, propertyPathText, true)
		if err != nil {
			return nil, nil, err
		}
		properties = append(properties, SchemaProperty{Name: property.Name, Schema: node})
	}
	return properties, required, nil
}

func (c *compiler) compileValue(input *ValueSchemaSpec, path string, allowRequired bool) (*JsonSchemaNode, error) {
	if input == nil {
		return nil, authorError(path + " must be a value schema object")
	}
	if err := c.enter(input, path); err != nil {
		return nil, err
	}
	defer delete(c.seen, input)
	if input.Required && !allowRequired {
		return nil, authorError(path + ".required is not supported by the value schema DSL")
	}
	node := &JsonSchemaNode{}
	reject := func(key string) error {
		return authorError(fmt.Sprintf("%s.%s is not supported by the value schema DSL", path, key))
	}
	scalarKeys := func() error {
		if input.Enum != nil {
			return reject("enum")
		}
		if input.Const != nil || input.HasConst {
			return reject("const")
		}
		return nil
	}

	if input.OneOf != nil {
		if input.Type != "" {
			return nil, authorError(path + " cannot declare both type and oneOf")
		}
		if err := scalarKeys(); err != nil {
			return nil, err
		}
		if input.Items != nil {
			return nil, reject("items")
		}
		if input.Properties != nil {
			return nil, reject("properties")
		}
		if input.AdditionalProperties != nil {
			return nil, reject("additionalProperties")
		}
		node.OneOf = make([]*JsonSchemaNode, len(input.OneOf))
		if err := copyAnnotations(input, node, path); err != nil {
			return nil, err
		}
		for index := range input.OneOf {
			branch, err := c.compileValue(&input.OneOf[index], fmt.Sprintf("%s.oneOf[%d]", path, index), false)
			if err != nil {
				return nil, err
			}
			node.OneOf[index] = branch
		}
		return node, nil
	}

	switch input.Type {
	case "json":
		if err := scalarKeys(); err != nil {
			return nil, err
		}
		if input.Items != nil {
			return nil, reject("items")
		}
		if input.Properties != nil {
			return nil, reject("properties")
		}
		if input.AdditionalProperties != nil {
			return nil, reject("additionalProperties")
		}
		if err := copyAnnotations(input, node, path); err != nil {
			return nil, err
		}
	case "object":
		if err := scalarKeys(); err != nil {
			return nil, err
		}
		if input.Items != nil {
			return nil, reject("items")
		}
		if input.AdditionalProperties == nil {
			return nil, authorError(path + ".additionalProperties must be explicitly true or false")
		}
		node.Type = SchemaObject
		if err := copyAnnotations(input, node, path); err != nil {
			return nil, err
		}
		additional := *input.AdditionalProperties
		node.AdditionalProperties = &additional
		if input.Properties != nil {
			properties, required, err := c.compilePropertyMap(input.Properties, path+".properties")
			if err != nil {
				return nil, err
			}
			node.Properties = properties
			if len(required) > 0 {
				node.Required = required
			}
		}
	case "array":
		if err := scalarKeys(); err != nil {
			return nil, err
		}
		if input.Properties != nil {
			return nil, reject("properties")
		}
		if input.AdditionalProperties != nil {
			return nil, reject("additionalProperties")
		}
		node.Type = SchemaArray
		if err := copyAnnotations(input, node, path); err != nil {
			return nil, err
		}
		if input.Items != nil {
			items, err := c.compileValue(input.Items, path+".items", false)
			if err != nil {
				return nil, err
			}
			node.Items = items
		}
	case "string", "number", "integer", "boolean", "null":
		if input.Items != nil {
			return nil, reject("items")
		}
		if input.Properties != nil {
			return nil, reject("properties")
		}
		if input.AdditionalProperties != nil {
			return nil, reject("additionalProperties")
		}
		node.Type = input.Type
		if err := copyAnnotations(input, node, path); err != nil {
			return nil, err
		}
		if input.Enum != nil {
			node.Enum = make([]any, len(input.Enum))
			for index, entry := range input.Enum {
				node.Enum[index] = normalizeScalar(entry)
			}
		}
		if input.Const != nil || input.HasConst {
			node.Const = normalizeScalar(input.Const)
			node.HasConst = true
		}
	default:
		return nil, authorError(path + ".type must be string/number/integer/boolean/null/array/object/json, or use oneOf")
	}
	return node, nil
}

// ValueSchemaSpecToJsonSchema compiles one author-facing value schema to
// the enforced raw JSON Schema subset. The author-only `json` node becomes
// an annotation-only schema.
func ValueSchemaSpecToJsonSchema(spec ValueSchemaSpec) (*JsonSchemaNode, error) {
	node, err := (&compiler{seen: map[any]bool{}}).compileValue(&spec, "schema", false)
	if err != nil {
		return nil, err
	}
	return AssertSupportedJsonSchema(node)
}

// ParameterSchemaSpecToJsonSchema compiles the implicit open parameter
// object into raw JSON Schema: `{type: 'object', properties, required?}`.
func ParameterSchemaSpecToJsonSchema(spec ParameterSchemaSpec) (*JsonSchemaNode, error) {
	properties, required, err := (&compiler{seen: map[any]bool{}}).compilePropertyMap(spec, "parameters")
	if err != nil {
		return nil, err
	}
	schema := &JsonSchemaNode{Type: SchemaObject, Properties: properties, Required: required}
	if _, err := AssertSupportedJsonSchema(schema); err != nil {
		return nil, err
	}
	return schema, nil
}

// ToolArgsError is invalid model-generated arguments for a typed tool.
type ToolArgsError struct {
	*dsherror.HarnessError
	// Violations in schema-walk order.
	Violations []string
}

// NewToolArgsError builds the error for the given violations.
func NewToolArgsError(violations []string) *ToolArgsError {
	return &ToolArgsError{
		HarnessError: dsherror.Named("ToolArgsError", "invalid arguments: "+strings.Join(violations, "; "), "INVALID_ARGS", nil),
		Violations:   violations,
	}
}

// ValidateArgs validates model-generated arguments against an implicit
// parameter schema; empty means valid.
func ValidateArgs(spec ParameterSchemaSpec, args any) []string {
	schema, err := ParameterSchemaSpecToJsonSchema(spec)
	if err != nil {
		if schemaErr, ok := err.(*JsonSchemaError); ok {
			return schemaErr.Violations
		}
		return []string{err.Error()}
	}
	return ValidateJsonSchemaValue(schema, args, "")
}

// DefineToolOutput is the canonical output schema plus pure projections of
// a DefineTool definition.
type DefineToolOutput[A, V any] struct {
	// Schema is enforced against every successful body or policy-replaced value.
	Schema ValueSchemaSpec
	// Render is the pure Native/model rendering of one validated value.
	Render func(args A, value V) []llm.ContentBlock
	// PresentationMeta is optional pure replayable presentation metadata.
	PresentationMeta func(args A, value V) any
}

// DefineToolOptions are the options of DefineTool. A is the decoded argument
// type (a struct, map[string]any, or json.RawMessage); V the canonical value
// type.
type DefineToolOptions[A, V any] struct {
	Name        string
	Description string
	Parameters  ParameterSchemaSpec
	Output      DefineToolOutput[A, V]
	// DeferLoading requests deferred loading of the definition.
	DeferLoading bool
	// TimeoutMs is an optional positive cooperative timeout budget (0 = none).
	TimeoutMs float64
	// Guidance is existing prompt guidance; see ToolDefinition.Guidance.
	Guidance *ToolGuidance
	// IsConcurrencySafe is the pure classifier for sibling overlap.
	IsConcurrencySafe func(args A) bool
	// Execute runs the tool after argument validation.
	Execute func(args A, exec *ToolExecution) (V, error)
	// ProjectContent installs execution-prepared content before result policies.
	ProjectContent func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	// FinalizeContent is the last-mile content transform for every outcome.
	FinalizeContent func(exec *ToolExecution, result *ToolExecutionResult) []llm.ContentBlock
	// PresentCall is the pure pending-state presenter.
	PresentCall func(args A) ToolCallView
	// PresentResult is the pure completed-state presenter.
	PresentResult func(args A, result ToolResult) ToolResultView
}

// decodeArgs decodes validated arguments into A.
func decodeArgs[A any](raw json.RawMessage) (A, error) {
	var args A
	if raw == nil {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, err
	}
	return args, nil
}

// DefineTool defines a first-party tool with typed arguments and strict
// execution validation. Replay-only presenters validate softly and fall back
// to generic rendering (nil) for obsolete logged arguments.
func DefineTool[A, V any](options DefineToolOptions[A, V]) (*ToolDefinition, error) {
	if options.TimeoutMs != 0 && (math.IsInf(options.TimeoutMs, 0) || math.IsNaN(options.TimeoutMs) || options.TimeoutMs <= 0) {
		return nil, fmt.Errorf("defineTool(%s): timeoutMs must be a positive finite number", options.Name)
	}
	parameters, err := ParameterSchemaSpecToJsonSchema(options.Parameters)
	if err != nil {
		return nil, err
	}
	outputSchema, err := ValueSchemaSpecToJsonSchema(options.Output.Schema)
	if err != nil {
		return nil, err
	}
	encodedParameters, err := parameters.MarshalJSON()
	if err != nil {
		return nil, err
	}
	validate := func(args json.RawMessage) []string {
		if args == nil {
			return []string{fmt.Sprintf("%q must be an object", "arguments")}
		}
		return ValidateJsonSchemaValue(parameters, args, "")
	}
	typedArgs := func(args json.RawMessage) (A, bool) {
		var zero A
		if len(validate(args)) > 0 {
			return zero, false
		}
		decoded, err := decodeArgs[A](args)
		if err != nil {
			return zero, false
		}
		return decoded, true
	}
	userRender := options.Output.Render
	userMeta := options.Output.PresentationMeta
	userExecute := options.Execute
	tool := &ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name:         options.Name,
			Description:  options.Description,
			Parameters:   encodedParameters,
			DeferLoading: options.DeferLoading,
		},
		Output: ToolOutputDefinition{
			Schema: outputSchema,
			Render: func(args, value json.RawMessage) ([]llm.ContentBlock, error) {
				typed, _ := decodeArgs[A](args)
				var decoded V
				if err := json.Unmarshal(value, &decoded); err != nil {
					return nil, err
				}
				if userRender == nil {
					return nil, fmt.Errorf("tool %q declares no output.render", options.Name)
				}
				return userRender(typed, decoded), nil
			},
		},
		TimeoutMs: options.TimeoutMs,
		Guidance:  options.Guidance,
		Execute: func(args json.RawMessage, exec *ToolExecution) (any, error) {
			if violations := validate(args); len(violations) > 0 {
				return nil, NewToolArgsError(violations)
			}
			typed, err := decodeArgs[A](args)
			if err != nil {
				return nil, NewToolArgsError([]string{err.Error()})
			}
			if userExecute == nil {
				return nil, fmt.Errorf("tool %q declares no execute", options.Name)
			}
			return userExecute(typed, exec)
		},
	}
	if userMeta != nil {
		tool.Output.PresentationMeta = func(args, value json.RawMessage) (any, error) {
			typed, _ := decodeArgs[A](args)
			var decoded V
			if err := json.Unmarshal(value, &decoded); err != nil {
				return nil, err
			}
			return userMeta(typed, decoded), nil
		}
	}
	if options.ProjectContent != nil {
		tool.ProjectContent = options.ProjectContent
	}
	if options.FinalizeContent != nil {
		tool.FinalizeContent = options.FinalizeContent
	}
	// Presentation is display-only and may run on replay of arbitrary logged
	// arguments, so it validates softly and falls back to nil.
	if options.PresentCall != nil {
		presentCall := options.PresentCall
		tool.PresentCall = func(args json.RawMessage) ToolCallView {
			typed, ok := typedArgs(args)
			if !ok {
				return nil
			}
			return presentCall(typed)
		}
	}
	if options.PresentResult != nil {
		presentResult := options.PresentResult
		tool.PresentResult = func(args json.RawMessage, result ToolResult) ToolResultView {
			typed, ok := typedArgs(args)
			if !ok {
				return nil
			}
			return presentResult(typed, result)
		}
	}
	if options.IsConcurrencySafe != nil {
		isSafe := options.IsConcurrencySafe
		tool.IsConcurrencySafe = func(args json.RawMessage) bool {
			typed, ok := typedArgs(args)
			if !ok {
				return false
			}
			return isSafe(typed)
		}
	}
	return tool, nil
}

// ProjectToolSchema omits execution and presentation callbacks from a tool
// definition. detachParameters copies the parameters for a caller-owned
// inspection result.
func ProjectToolSchema(definition *ToolDefinition, detachParameters bool) (llm.ToolSchema, error) {
	description, parameters := definition.Description, definition.Parameters
	if definition.SchemaProjection != nil {
		var err error
		if description, parameters, err = definition.SchemaProjection(); err != nil {
			return llm.ToolSchema{}, err
		}
	}
	if detachParameters {
		detached, err := snapshotJSON(parameters)
		if err != nil {
			return llm.ToolSchema{}, fmt.Errorf("tool %q parameters must be lossless JSON before schema projection", definition.Name)
		}
		parameters = detached
	}
	return llm.ToolSchema{
		Name:         definition.Name,
		Description:  description,
		Parameters:   parameters,
		DeferLoading: definition.DeferLoading,
	}, nil
}
