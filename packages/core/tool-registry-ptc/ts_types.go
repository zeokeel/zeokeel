// Port of DSH packages/core/tool-registry-ptc/src/ts-types.ts.
//
// PTC mode codegen: the pure projection from registered tool schemas to the
// TypeScript SDK text the model programs against (the `tools:sdk` prompt
// section). ProjectToolSchema (native function calling) and this file (the
// generated `declare const tools` API) are two projections of the same
// definitions.

package toolregistryptc

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// ToolSdkSchema is the internal PTC mode projection: the model-facing schema
// plus the canonical output schema.
type ToolSdkSchema struct {
	Name        string
	Description string
	// Parameters is the model-facing parameter schema (any carrier
	// tools.AssertSupportedJsonSchema accepts; raw JSON keeps key order).
	Parameters any
	// Output is the validated canonical value returned by the tool binding.
	Output any
}

// identifier matches property names that are valid bare TS identifiers;
// anything else is quoted.
var identifier = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// renderKey renders an object key: bare when it is a valid identifier,
// quoted otherwise (every name stays reachable, no aliasing).
func renderKey(name string) string {
	if identifier.MatchString(name) {
		return name
	}
	return jsonStringify(name)
}

// pad is one indent-deep line prefix (two spaces per level).
func pad(indent int) string { return strings.Repeat("  ", indent) }

// jsWhitespace is JavaScript's `\s` class.
var jsWhitespace = regexp.MustCompile(`[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)

// docLines is a one-line JSDoc block for a schema description, or no lines
// when there is none.
func docLines(description *string, indent int) []string {
	if description == nil || *description == "" {
		return nil
	}
	// Collapse prose to stable one-line docs and escape comment closers so a
	// schema description cannot terminate generated JSDoc.
	collapsed := strings.TrimSpace(jsWhitespace.ReplaceAllString(*description, " "))
	return []string{pad(indent) + "/** " + strings.ReplaceAll(collapsed, "*/", `*\/`) + " */"}
}

// jsonStringify is JavaScript JSON.stringify of a scalar.
func jsonStringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	text := strings.TrimSuffix(buffer.String(), "\n")
	// JSON.stringify leaves U+2028/U+2029 unescaped.
	text = strings.ReplaceAll(text, ` `, " ")
	return strings.ReplaceAll(text, ` `, " ")
}

// renderConstrainedScalar renders a validated scalar const/enum, falling
// back to the broad type.
func renderConstrainedScalar(node *tools.JsonSchemaNode) string {
	broad := node.Type
	if broad == tools.SchemaInteger {
		broad = tools.SchemaNumber
	}
	if node.HasConst {
		return jsonStringify(node.Const)
	}
	if node.Enum != nil {
		parts := make([]string, len(node.Enum))
		for index, value := range node.Enum {
			parts[index] = jsonStringify(value)
		}
		return strings.Join(parts, " | ")
	}
	return broad
}

// typeDocument is a rendered type plus whether it contains a union or
// intersection (the array-parenthesization test).
type typeDocument struct {
	text                        string
	containsUnionOrIntersection bool
}

func textDocument(text string) typeDocument {
	return typeDocument{text: text, containsUnionOrIntersection: strings.ContainsAny(text, "|&")}
}

// renderSupportedSchema renders an already asserted schema. Go grows its
// stack, so this recurses where DSH keeps an explicit frame stack.
func renderSupportedSchema(node *tools.JsonSchemaNode, indent int) typeDocument {
	if node.OneOf != nil {
		var builder strings.Builder
		contains := false
		for index, child := range node.OneOf {
			if index > 0 {
				builder.WriteString(" | ")
				contains = true
			}
			document := renderSupportedSchema(child, indent)
			contains = contains || document.containsUnionOrIntersection
			builder.WriteString(document.text)
		}
		return typeDocument{text: builder.String(), containsUnionOrIntersection: contains}
	}
	switch node.Type {
	case "":
		return textDocument("JsonValue")
	case tools.SchemaString, tools.SchemaNumber, tools.SchemaInteger, tools.SchemaBoolean, tools.SchemaNull:
		return textDocument(renderConstrainedScalar(node))
	case tools.SchemaArray:
		if node.Items == nil {
			return textDocument("JsonValue[]")
		}
		child := renderSupportedSchema(node.Items, indent)
		if child.containsUnionOrIntersection {
			return typeDocument{text: "(" + child.text + ")[]", containsUnionOrIntersection: true}
		}
		return typeDocument{text: child.text + "[]"}
	case tools.SchemaObject:
		open := node.AdditionalProperties == nil || *node.AdditionalProperties
		if len(node.Properties) == 0 {
			if open {
				return textDocument("Record<string, JsonValue>")
			}
			return textDocument("Record<string, never>")
		}
		var builder strings.Builder
		contains := false
		builder.WriteString("{")
		for _, property := range node.Properties {
			child := renderSupportedSchema(property.Schema, indent+1)
			contains = contains || child.containsUnionOrIntersection
			for _, line := range docLines(property.Schema.Description, indent+1) {
				builder.WriteString("\n" + line)
				contains = contains || strings.ContainsAny(line, "|&")
			}
			optional := "?"
			if slices.Contains(node.Required, property.Name) {
				optional = ""
			}
			member := pad(indent+1) + renderKey(property.Name) + optional + ": "
			contains = contains || strings.ContainsAny(member, "|&")
			builder.WriteString("\n" + member + child.text + ";")
		}
		builder.WriteString("\n" + pad(indent) + "}")
		if open {
			return typeDocument{text: builder.String() + " & Record<string, JsonValue>", containsUnionOrIntersection: true}
		}
		return typeDocument{text: builder.String(), containsUnionOrIntersection: contains}
	}
	return textDocument("unknown")
}

// JsonSchemaToTs maps one enforced JSON-Schema node to a TypeScript type
// literal. It supports every unified schema construct and returns `unknown`
// for malformed or unsupported inputs without failing. indent is the
// indentation level for nested object members.
func JsonSchemaToTs(schema any, indent int) (rendered string) {
	defer func() {
		if recover() != nil {
			rendered = "unknown"
		}
	}()
	node, err := tools.AssertSupportedJsonSchema(schema)
	if err != nil || node == nil {
		return "unknown"
	}
	return renderSupportedSchema(node, indent).text
}

// renderSdkInstructions renders the argument and call instructions for the
// selected execution syntax.
func renderSdkInstructions(programFormat ptcruntime.PtcProgramFormat) string {
	programDescription := "the program to execute"
	if programFormat == ptcruntime.FormatFunctionBody {
		programDescription = "the body of an async TypeScript function (erasable syntax only — no `enum` or namespaces; type annotations are advisory, the code runs type-stripped)"
	}
	return "## Writing code for run_code\n\n`run_code` takes two required arguments: `code`, " + programDescription +
		", and `description`, a short summary of what the program does. The declarations below are SDK bindings for this program. A declaration does not make its name a directly callable tool; only names supplied as separate tool schemas may be called directly."
}

// sdkProgramInstructions are the tool execution and output instructions.
const sdkProgramInstructions = "Inside the program:\n\n" +
	"- Call tools as `await tools.name(args)` — quoted access for exotic names: `tools[\"my-tool\"](args)`. Every call resolves to its declared value, which may be an Image. Tool arguments must be lossless JSON.\n" +
	"- A FAILED tool call rejects with `ToolCallError`, whose `toolName` identifies the failed tool and whose `message` is human-readable — `try/catch` it to handle and continue.\n" +
	"- Independent read-only calls MAY overlap under `Promise.all` (safe calls run concurrently; mutating calls run alone, in submission order). Sequence dependent work with `await`.\n" +
	"- Show selected values and images with `inspect(...values)`; every other intermediate result stays out of the conversation, so extract just what you need.\n" +
	"- Inspecting a tool result directly shows the text that tool call returns; for example, `inspect(await tools.read({ file_path: 'README.md' }))` prints its line-numbered content.\n\n" +
	"Program-only SDK bindings:"

// acceptsExampleString is whether one string schema accepts the literal
// used by the bash example.
func acceptsExampleString(schema *tools.JsonSchemaNode, value string) bool {
	return schema != nil && schema.Type == tools.SchemaString &&
		(!schema.HasConst || schema.Const == value) &&
		(schema.Enum == nil || slices.Contains(schema.Enum, any(value)))
}

// renderBashExample renders the bash example only when its literal
// arguments satisfy the current parameter schema.
func renderBashExample(schemas []ToolSdkSchema) string {
	index := slices.IndexFunc(schemas, func(schema ToolSdkSchema) bool { return schema.Name == "bash" })
	if index < 0 {
		return ""
	}
	parameters, err := tools.AssertSupportedJsonSchema(schemas[index].Parameters)
	if err != nil || parameters == nil || parameters.Type != tools.SchemaObject {
		return ""
	}
	for _, name := range parameters.Required {
		if name != "command" && name != "description" {
			return ""
		}
	}
	if !acceptsExampleString(parameters.Property("command"), "pwd") {
		return ""
	}
	needsDescription := slices.Contains(parameters.Required, "description")
	if needsDescription && !acceptsExampleString(parameters.Property("description"), "Show current directory") {
		return ""
	}
	description := ""
	if needsDescription {
		description = "description: 'Show current directory', "
	}
	program := "inspect(await tools.bash({ " + description + "command: 'pwd' }))"
	return " When no separate `bash` schema is supplied, invoke a declared `bash` binding inside `run_code`:\n\n`run_code({ code: \"" + program + "\", description: \"Show current directory\" })`"
}

// RenderToolsSdk renders the full `tools:sdk` prompt section: the fixed
// usage instructions plus one `declare const tools` interface covering every
// given tool. Tools are emitted in code-unit name order (stable), so an
// unchanged tool set produces byte-identical text. programFormat "" is
// `function-body`.
func RenderToolsSdk(schemas []ToolSdkSchema, programFormat ptcruntime.PtcProgramFormat) string {
	if programFormat == "" {
		programFormat = ptcruntime.FormatFunctionBody
	}
	sorted := slices.Clone(schemas)
	slices.SortStableFunc(sorted, func(a, b ToolSdkSchema) int { return compareCodeUnits(a.Name, b.Name) })
	argsMembers := []string{}
	outputMembers := []string{}
	for _, schema := range sorted {
		description := schema.Description
		argsMembers = append(argsMembers, docLines(&description, 1)...)
		argsMembers = append(argsMembers, pad(1)+renderKey(schema.Name)+": "+JsonSchemaToTs(schema.Parameters, 1)+";")
		// FIXME (DSH): derive program return types from tool-declared
		// adaptations, together with the binding adapter in ptc.go.
		output := "Image"
		if schema.Name != "read_image" {
			output = JsonSchemaToTs(schema.Output, 1)
			if schema.Name == "cua" {
				output = "Image | " + output
			}
		}
		outputMembers = append(outputMembers, pad(1)+renderKey(schema.Name)+": "+output+";")
	}
	block := func(name string, members []string) string {
		if len(members) == 0 {
			return "interface " + name + " {}"
		}
		return "interface " + name + " {\n" + strings.Join(members, "\n") + "\n}"
	}
	declaration := strings.Join([]string{
		"declare class Image { private constructor(); readonly attachmentId: string; readonly path: string; readonly width: number; readonly height: number; }",
		"declare function inspect(...values: unknown[]): void;",
		block("ToolArgsMap", argsMembers),
		block("ToolOutputMap", outputMembers),
		"type ToolName = keyof ToolOutputMap",
		strings.Join([]string{"declare class ToolCallError extends Error {", `  readonly name: "ToolCallError";`, "  readonly toolName: ToolName;", "}"}, "\n"),
		strings.Join([]string{"declare const tools: {", "  [K in ToolName]: (args: ToolArgsMap[K]) => Promise<ToolOutputMap[K]>;", "}"}, "\n"),
	}, "\n\n")
	jsonValue := "type JsonValue = null | boolean | number | string | JsonValue[] | { [key: string]: JsonValue }"
	return renderSdkInstructions(programFormat) + renderBashExample(sorted) + "\n\n" + sdkProgramInstructions +
		"\n\n```ts\n" + jsonValue + "\n\n" + declaration + "\n```"
}

// compareCodeUnits orders strings by UTF-16 code units (JavaScript `<`).
func compareCodeUnits(a, b string) int {
	ua, ub := utf16Units(a), utf16Units(b)
	return slices.Compare(ua, ub)
}

func utf16Units(s string) []uint16 {
	units := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			units = append(units, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
			continue
		}
		units = append(units, uint16(r))
	}
	return units
}
