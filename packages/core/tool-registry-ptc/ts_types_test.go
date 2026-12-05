// Port of DSH packages/core/tool-registry-ptc/tests/ts-types.spec.ts.

package toolregistryptc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

func raw(text string) json.RawMessage { return json.RawMessage(text) }

func TestJsonSchemaToTsMapsEveryUnifiedSchemaConstruct(t *testing.T) {
	cases := []struct{ schema, expected string }{
		{`{"type":"string"}`, "string"},
		{`{"type":"number"}`, "number"},
		{`{"type":"integer"}`, "number"},
		{`{"type":"boolean"}`, "boolean"},
		{`{"type":"null"}`, "null"},
		{`{"type":"string","enum":["a","b"]}`, `"a" | "b"`},
		{`{"type":"number","enum":[1,2]}`, "1 | 2"},
		{`{"type":"integer","const":2}`, "2"},
		{`{"type":"boolean","const":true}`, "true"},
		{`{"type":"null","const":null}`, "null"},
		{`{"type":"string","enum":["a","b"],"const":"a"}`, `"a"`},
		{`{"oneOf":[{"type":"string"},{"type":"null"}]}`, "string | null"},
		{`{"type":"array","items":{"type":"number"}}`, "number[]"},
		{`{"type":"array","items":{"type":"string","enum":["x","y"]}}`, `("x" | "y")[]`},
		{`{"type":"array"}`, "JsonValue[]"},
		{`{"type":"object"}`, "Record<string, JsonValue>"},
		{`{"type":"object","additionalProperties":false}`, "Record<string, never>"},
		{`{"type":"object","properties":{}}`, "Record<string, JsonValue>"},
		{`{"type":"object","properties":{},"additionalProperties":false}`, "Record<string, never>"},
		{`{"type":"object","additionalProperties":false,"properties":{"id":{"type":"integer"},"label":{"type":"string"}},"required":["id"]}`,
			strings.Join([]string{"{", "  id: number;", "  label?: string;", "}"}, "\n")},
		{`{}`, "JsonValue"},
	}
	for _, c := range cases {
		if got := JsonSchemaToTs(raw(c.schema), 0); got != c.expected {
			t.Errorf("%s: got %q want %q", c.schema, got, c.expected)
		}
	}
}

func TestJsonSchemaToTsRendersObjectsWithDocs(t *testing.T) {
	schema, err := tools.ParameterSchemaSpecToJsonSchema(tools.ParameterSchemaSpec{
		tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Absolute file path"}),
		tools.Prop("limit", tools.ValueSchemaSpec{Type: "number"}),
		tools.Prop("opts", tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Bool(true),
			Properties: tools.ParameterSchemaSpec{tools.Prop("deep", tools.ValueSchemaSpec{Type: "boolean", Required: true})}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"{",
		"  /** Absolute file path */",
		"  path: string;",
		"  limit?: number;",
		"  opts?: {",
		"    deep: boolean;",
		"  } & Record<string, JsonValue>;",
		"} & Record<string, JsonValue>",
	}, "\n")
	if got := JsonSchemaToTs(schema, 0); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestJsonSchemaToTsIsTotal(t *testing.T) {
	for _, schema := range []any{nil, raw(`null`), raw(`42`), raw(`"string-schema"`), raw(`{"oneOf":[{"type":"string"}]}`),
		raw(`{"$ref":"#/defs/x"}`), raw(`{"type":"object","properties":7}`), raw(`{"type":"object","properties":{"bad":{"$ref":"x"}}}`),
		raw(`{"type":"string","enum":[1,2]}`), raw(`{"type":"string","enum":[]}`)} {
		_ = JsonSchemaToTs(schema, 0)
	}
	for _, schema := range []string{
		`{"oneOf":[]}`,
		`{"type":"object","properties":7}`,
		`{"type":"object","properties":{"bad":{"$ref":"x"}},"required":["bad"]}`,
		`{"type":"string","enum":[1,2]}`,
		`{"type":"string","enum":[]}`,
		`{"type":"object","properties":{"a":{"type":"string"}},"required":[7]}`,
		`{"type":"object","properties":{"weird":42}}`,
	} {
		if got := JsonSchemaToTs(raw(schema), 0); got != "unknown" {
			t.Errorf("%s: %q", schema, got)
		}
	}
}

func TestJsonSchemaToTsEscapesCommentCloser(t *testing.T) {
	rendered := JsonSchemaToTs(raw(`{"type":"object","properties":{"glob":{"type":"string","description":"a pattern like packages/*/tool-*/ over here"}}}`), 0)
	if strings.Contains(rendered, "tool-*/ over") || !strings.Contains(rendered, `tool-*\/ over`) {
		t.Fatal(rendered)
	}
}

func TestJsonSchemaToTsRendersDeeplyNestedUnions(t *testing.T) {
	const depth = 5_000
	// Go JSON shapes: encoding/json caps nesting at 10000, below this depth.
	var schema any = map[string]any{"type": "string"}
	for index := 0; index < depth; index++ {
		schema = map[string]any{"oneOf": []any{schema, map[string]any{"type": "null"}}}
	}
	rendered := JsonSchemaToTs(schema, 0)
	if !strings.HasPrefix(rendered, "string | null") || len(rendered) != len("string")+depth*len(" | null") {
		t.Fatal(len(rendered))
	}
}

func parameterSchema(t *testing.T, spec tools.ParameterSchemaSpec) json.RawMessage {
	t.Helper()
	node, err := tools.ParameterSchemaSpecToJsonSchema(spec)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := node.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func sdkFixtures(t *testing.T) (bash, exotic ToolSdkSchema) {
	bash = ToolSdkSchema{
		Name: "bash", Description: "Run a shell command.",
		Parameters: parameterSchema(t, tools.ParameterSchemaSpec{
			tools.Prop("command", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("description", tools.ValueSchemaSpec{Type: "string", Required: true}),
		}),
		Output: raw(`{"type":"object","additionalProperties":false,"properties":{"exitCode":{"type":"integer"}},"required":["exitCode"]}`),
	}
	exotic = ToolSdkSchema{
		Name: "my-mcp.tool", Description: "Exotic name.",
		Parameters: parameterSchema(t, tools.ParameterSchemaSpec{}),
		Output:     raw(`{"type":"array","items":{"type":"string"}}`),
	}
	return bash, exotic
}

func mustContain(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in\n%s", part, text)
		}
	}
}

func mustNotContain(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Fatalf("unexpected %q in\n%s", part, text)
		}
	}
}

func TestRenderToolsSdkDeclaresEveryToolInOrder(t *testing.T) {
	bash, exotic := sdkFixtures(t)
	text := RenderToolsSdk([]ToolSdkSchema{exotic, bash}, "")
	mustContain(t, text, "interface ToolArgsMap {", "interface ToolOutputMap {", "type ToolName = keyof ToolOutputMap",
		"declare class ToolCallError extends Error", "readonly toolName: ToolName;", "declare const tools: {",
		"readonly attachmentId: string;", "type JsonValue = null | boolean | number | string", `"my-mcp.tool":`,
		"exitCode: number;", `"my-mcp.tool": string[];`, "[K in ToolName]: (args: ToolArgsMap[K]) => Promise<ToolOutputMap[K]>;",
		"/** Run a shell command. */", "and `description`, a short summary of what the program does",
		"rejects with `ToolCallError`", "MAY overlap under `Promise.all`", "lossless JSON")
	if strings.Index(text, "bash: {") <= 0 || strings.Index(text, "bash:") >= strings.Index(text, `"my-mcp.tool":`) {
		t.Fatal(text)
	}
}

func TestRenderToolsSdkImageResults(t *testing.T) {
	var schemas []ToolSdkSchema
	for _, name := range []string{"read_image", "cua"} {
		schemas = append(schemas, ToolSdkSchema{Name: name, Description: "Image-producing tool.", Parameters: raw(`{}`), Output: raw(`{"type":"string"}`)})
	}
	text := RenderToolsSdk(schemas, "")
	outputs := text[strings.Index(text, "interface ToolOutputMap"):strings.Index(text, "type ToolName")]
	mustContain(t, outputs, "read_image: Image;", "cua: Image | string;")
}

func TestRenderToolsSdkInstructions(t *testing.T) {
	bash, exotic := sdkFixtures(t)
	text := RenderToolsSdk([]ToolSdkSchema{bash}, "")
	mustContain(t, text, "`code`", "`description`", "two required arguments: `code`",
		"A declaration does not make its name a directly callable tool",
		"only names supplied as separate tool schemas may be called directly",
		"`run_code({ code: \"inspect(await tools.bash({ description: 'Show current directory', command: 'pwd' }))\", description: \"Show current directory\" })`",
		"Program-only SDK bindings:", "inspect(await tools.bash(",
		"- Show selected values and images with `inspect(...values)`; every other intermediate result stays out of the conversation, so extract just what you need.",
		"- Inspecting a tool result directly shows the text that tool call returns; for example, `inspect(await tools.read({ file_path: 'README.md' }))` prints its line-numbered content.",
		"body of an async TypeScript function")
	mustNotContain(t, text, "The available tools:", "TypeScript REPL statements")

	repl := RenderToolsSdk([]ToolSdkSchema{bash}, "repl")
	mustContain(t, repl, `run_code({ code: "inspect(await tools.bash(`)
	mustNotContain(t, repl, "return await tools.bash(", "the body of an async TypeScript function", "Emit results with `return`")

	mustNotContain(t, RenderToolsSdk([]ToolSdkSchema{exotic}, ""), "tools.bash(")
}

func TestRenderToolsSdkBashExampleFollowsTheBinding(t *testing.T) {
	bash, _ := sdkFixtures(t)
	with := func(parameters any) ToolSdkSchema {
		copy := bash
		copy.Parameters = parameters
		return copy
	}
	commandOnly := with(parameterSchema(t, tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string", Required: true})}))
	mustContain(t, RenderToolsSdk([]ToolSdkSchema{commandOnly}, ""), "tools.bash({ command: 'pwd' })")
	incompatible := with(parameterSchema(t, tools.ParameterSchemaSpec{
		tools.Prop("command", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("cwd", tools.ValueSchemaSpec{Type: "string", Required: true}),
	}))
	mustNotContain(t, RenderToolsSdk([]ToolSdkSchema{incompatible}, ""), "tools.bash(")
	for _, schema := range []string{
		`{"type":"string"}`,
		`{"type":"object","properties":{}}`,
		`{"type":"object","properties":{"command":{"type":"number"}}}`,
		`{"type":"object","properties":{"command":{"type":"string","const":"date"}}}`,
		`{"type":"object","properties":{"command":{"type":"string","enum":["date"]}}}`,
		`{"type":"object","properties":{"command":{"type":"string"},"description":{"type":"number"}},"required":["command","description"]}`,
	} {
		mustNotContain(t, RenderToolsSdk([]ToolSdkSchema{with(raw(schema))}, ""), "tools.bash(")
	}
	constrained := with(raw(`{"type":"object","properties":{"command":{"type":"string","const":"pwd","enum":["pwd"]}}}`))
	mustContain(t, RenderToolsSdk([]ToolSdkSchema{constrained}, ""), "tools.bash({ command: 'pwd' })")
}

func TestRenderToolsSdkIsDeterministic(t *testing.T) {
	bash, exotic := sdkFixtures(t)
	if RenderToolsSdk([]ToolSdkSchema{bash, exotic}, "") != RenderToolsSdk([]ToolSdkSchema{exotic, bash}, "") {
		t.Fatal("order-dependent")
	}
	if RenderToolsSdk([]ToolSdkSchema{bash, bash}, "") != RenderToolsSdk([]ToolSdkSchema{bash, bash}, "") {
		t.Fatal("unstable")
	}
	text := RenderToolsSdk(nil, "")
	mustContain(t, text, "interface ToolArgsMap {}", "interface ToolOutputMap {}")
}
