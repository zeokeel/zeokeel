// Port of the DSH packages/core/tools/tests/schema.spec.ts cases that have a
// Go counterpart (the TypeScript-only type inference cases do not).

package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestParameterSpecsCompileToObjectSchemasInDeclarationOrder(t *testing.T) {
	node, err := ParameterSchemaSpecToJsonSchema(ParameterSchemaSpec{
		Prop("path", ValueSchemaSpec{Type: "string", Description: "file", Required: true}),
		Prop("limit", ValueSchemaSpec{Type: "integer"}),
		Prop("mode", ValueSchemaSpec{Type: "string", Enum: []any{"a", "b"}, Required: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(node)
	want := `{"type":"object","properties":{"path":{"type":"string","description":"file"},"limit":{"type":"integer"},"mode":{"type":"string","enum":["a","b"]}},"required":["path","mode"]}`
	if string(encoded) != want {
		t.Fatalf("%s\nwant %s", encoded, want)
	}
}

func TestValueSpecsRejectUnsupportedAuthoring(t *testing.T) {
	for _, spec := range []ValueSchemaSpec{
		{Type: "object"},
		{Type: "tuple"},
		{Type: "string", Enum: []any{}},
	} {
		if _, err := ValueSchemaSpecToJsonSchema(spec); err == nil {
			t.Fatalf("%+v accepted", spec)
		}
	}
}

func TestValidateArgsReportsViolations(t *testing.T) {
	spec := ParameterSchemaSpec{Prop("path", ValueSchemaSpec{Type: "string", Required: true})}
	if got := ValidateArgs(spec, json.RawMessage(`{"path":"x"}`)); len(got) != 0 {
		t.Fatal(got)
	}
	if got := ValidateArgs(spec, json.RawMessage(`{}`)); len(got) != 1 || !strings.Contains(got[0], "path") {
		t.Fatal(got)
	}
}

type pathArgs struct {
	Path string `json:"path"`
}

func definePathTool(t *testing.T) *ToolDefinition {
	t.Helper()
	tool, err := DefineTool(DefineToolOptions[pathArgs, string]{
		Name:        "path_tool",
		Description: "d",
		Parameters:  ParameterSchemaSpec{Prop("path", ValueSchemaSpec{Type: "string", Required: true})},
		Output: DefineToolOutput[pathArgs, string]{
			Schema: ValueSchemaSpec{Type: "string"},
			Render: func(args pathArgs, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(args.Path + "=" + value)}
			},
		},
		Execute: func(args pathArgs, _ *ToolExecution) (string, error) { return "ok:" + args.Path, nil },
		PresentCall: func(args pathArgs) ToolCallView {
			return GenericCallView{Title: args.Path}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestDefineToolValidatesArgumentsBeforeTheBody(t *testing.T) {
	tool := definePathTool(t)
	value, err := tool.Execute(json.RawMessage(`{"path":"a"}`), &ToolExecution{})
	if err != nil || value != "ok:a" {
		t.Fatal(value, err)
	}
	_, err = tool.Execute(json.RawMessage(`{"path":3}`), &ToolExecution{})
	var argsErr *ToolArgsError
	if !errors.As(err, &argsErr) || argsErr.ErrorCode() != "INVALID_ARGS" {
		t.Fatal(err)
	}
	content, err := tool.Output.Render(json.RawMessage(`{"path":"a"}`), json.RawMessage(`"v"`))
	if err != nil || content[0].Text != "a=v" {
		t.Fatal(content, err)
	}
}

func TestDefineToolPresentersValidateSoftly(t *testing.T) {
	tool := definePathTool(t)
	if view := tool.PresentCall(json.RawMessage(`{"path":"a"}`)); view == nil {
		t.Fatal("valid presenter arguments rejected")
	}
	if view := tool.PresentCall(json.RawMessage(`{"path":1}`)); view != nil {
		t.Fatal("obsolete arguments must fall back to the generic view")
	}
}

func TestDefineToolRejectsInvalidTimeouts(t *testing.T) {
	if _, err := DefineTool(DefineToolOptions[pathArgs, string]{Name: "x", TimeoutMs: -1, Output: DefineToolOutput[pathArgs, string]{Schema: ValueSchemaSpec{Type: "string"}}}); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestProjectToolSchemaKeepsTheModelFacingShape(t *testing.T) {
	schema, err := ProjectToolSchema(definePathTool(t), true)
	if err != nil || schema.Name != "path_tool" || string(schema.Parameters) != `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}` {
		t.Fatal(schema, err)
	}
}
