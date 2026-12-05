// Port of DSH packages/test-support/tool-testkit/tests/model-call.spec.ts.

package tooltestkit_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	native "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// received records the argument and agent of every fixture execution.
type receivedRecord struct {
	Args  map[string]any
	Agent any
}

// setup mounts DSH's spec topology: session-projection registry, system
// prompt, tools, a native root, and one `echo` tool.
func setup(t *testing.T) (cordis.Context, *[]receivedRecord) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{sessionprojection.Plugin{}, &systemprompt.Plugin{}, &tools.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
	}
	service, ok := cordis.Get(root, tools.Key)
	if !ok || service == nil {
		t.Fatal("tools service missing")
	}
	if _, err := service.SetRoot(root, native.NewNativeToolRegistry()); err != nil {
		t.Fatal(err)
	}
	received := &[]receivedRecord{}
	echo, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name:        "echo",
		Description: "Return the text argument.",
		Parameters:  tools.ParameterSchemaSpec{tools.Prop("text", tools.ValueSchemaSpec{Type: "string"})},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(args map[string]any, exec *tools.ToolExecution) (string, error) {
			text, _ := args["text"].(string)
			*received = append(*received, receivedRecord{Args: args, Agent: exec.Agent})
			return text, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register(root, echo); err != nil {
		t.Fatal(err)
	}
	return root, received
}

// decodeValue decodes a result's canonical JSON value.
func decodeValue(t *testing.T, result tools.ToolExecutionResult) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("value %s: %v", result.Value, err)
	}
	return value
}

func TestSerializesModelArgumentsAndReturnsTheSelectedRootEntryResultWithoutAnAgent(t *testing.T) {
	root, received := setup(t)
	result, err := tooltestkit.ExecuteModelToolFixture(root, tooltestkit.ModelToolFixtureInput{
		CallID:    llm.ToolCallID("fixture"),
		Name:      "echo",
		Arguments: json.RawMessage(`{"text":"hello"}`),
		Signal:    context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected failure: %s", result.Error.Message)
	}
	if got := decodeValue(t, result); got != "hello" {
		t.Fatalf("value = %v, want hello", got)
	}
	if len(result.Content) != 1 || result.Content[0].Type != llm.BlockText || result.Content[0].Text != "hello" {
		t.Fatalf("content = %+v", result.Content)
	}
	if len(*received) != 1 || (*received)[0].Args["text"] != "hello" || (*received)[0].Agent != nil {
		t.Fatalf("received = %+v", *received)
	}
}

func TestRejectsUnencodableModelArgumentsBeforeRunningTheBatch(t *testing.T) {
	root, received := setup(t)
	_, err := tooltestkit.ExecuteModelToolFixture(root, tooltestkit.ModelToolFixtureInput{
		CallID: llm.ToolCallID("fixture"),
		Name:   "echo",
		Signal: context.Background(),
	})
	if err == nil || !strings.Contains(err.Error(), "Model tool fixture arguments must encode as JSON") {
		t.Fatalf("err = %v", err)
	}
	if len(*received) != 0 {
		t.Fatalf("received = %+v, want none", *received)
	}
}

func TestRunsAKnownDefinitionWithoutARegistryLookupAndRefusesOtherNames(t *testing.T) {
	root, _ := setup(t)
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name:        "binding",
		Description: "A definition no root offers.",
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "bound", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	input := func(name string) tools.ToolExecutionInput {
		return tools.ToolExecutionInput{
			CallID:    llm.ToolCallID("binding"),
			Name:      name,
			Arguments: json.RawMessage(`{}`),
			Signal:    context.Background(),
		}
	}
	bound, err := tooltestkit.ExecuteDefinitionFixture(root, definition, input("binding"))
	if err != nil {
		t.Fatal(err)
	}
	if bound.IsError || decodeValue(t, bound) != "bound" {
		t.Fatalf("bound = %+v (%s)", bound, bound.Value)
	}
	other, err := tooltestkit.ExecuteDefinitionFixture(root, definition, input("other"))
	if err != nil {
		t.Fatal(err)
	}
	if !other.IsError || other.Error == nil || other.Error.Info == nil || other.Error.Info.Code != "UNKNOWN_TOOL" {
		t.Fatalf("other = %+v", other)
	}
}

func TestExecuteToolFixtureResolvesTheRegistryEntryAndHonoursTheStepDeclarations(t *testing.T) {
	root, _ := setup(t)
	result, err := tooltestkit.ExecuteToolFixture(root, tools.ToolExecutionInput{
		CallID:    llm.ToolCallID("fixture"),
		Name:      "echo",
		Arguments: json.RawMessage(`{"text":"hi"}`),
		Signal:    context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || decodeValue(t, result) != "hi" {
		t.Fatalf("result = %+v (%s)", result, result.Value)
	}
	// A step that declared nothing admits nothing.
	step := &tools.ToolStep{}
	hidden, err := tooltestkit.ExecuteToolFixture(root, tools.ToolExecutionInput{
		CallID:    llm.ToolCallID("fixture-step"),
		Name:      "echo",
		Arguments: json.RawMessage(`{"text":"hi"}`),
		Signal:    context.Background(),
		ToolStep:  step,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hidden.IsError || hidden.Error == nil || hidden.Error.Info == nil || hidden.Error.Info.Code != "UNKNOWN_TOOL" {
		t.Fatalf("hidden = %+v", hidden)
	}
}

func TestDefineContentToolFixtureUsesItsContentBlocksAsTheCanonicalValue(t *testing.T) {
	root, _ := setup(t)
	fixture, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name:        "content",
		Description: "Return a test message.",
		Parameters:  tools.ParameterSchemaSpec{},
		Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("hello")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteDefinitionFixture(root, fixture, tools.ToolExecutionInput{
		CallID:    llm.ToolCallID("content"),
		Name:      "content",
		Arguments: json.RawMessage(`{}`),
		Signal:    context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected failure: %s", result.Error.Message)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "hello" {
		t.Fatalf("content = %+v", result.Content)
	}
	var blocks []llm.ContentBlock
	if err := json.Unmarshal(result.Value, &blocks); err != nil {
		t.Fatalf("value %s: %v", result.Value, err)
	}
	if len(blocks) != 1 || blocks[0].Text != "hello" {
		t.Fatalf("value = %+v", blocks)
	}
}

func TestListsDeclaredEntriesOrTheBindingsAPTCStepDeclaresInItsSDK(t *testing.T) {
	names, err := tooltestkit.StepToolNames(tooltestkit.StepToolAssembly{
		Tools: []llm.ToolSchema{{Name: "write"}, {Name: "read"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "read,write" {
		t.Fatalf("declared names = %v", names)
	}
	sdk := strings.Join([]string{
		"```ts",
		"interface ToolArgsMap {",
		"  /** Read a file. */",
		"  read: {",
		"    file_path: string;",
		"  };",
		`  "mcp-server.tool"?: {};`,
		"}",
		"",
		"interface ToolOutputMap {",
		"  read: string;",
		"}",
		"```",
	}, "\n")
	names, err = tooltestkit.StepToolNames(tooltestkit.StepToolAssembly{
		Tools:    []llm.ToolSchema{{Name: "run_code"}},
		Sections: []tooltestkit.PromptSection{{Name: "tools:sdk", Text: sdk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "mcp-server.tool,read" {
		t.Fatalf("sdk names = %v", names)
	}
	names, err = tooltestkit.StepToolNames(tooltestkit.StepToolAssembly{
		Tools:    []llm.ToolSchema{{Name: "run_code"}},
		Sections: []tooltestkit.PromptSection{{Name: "tools:sdk", Text: "no declarations"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 0 {
		t.Fatalf("undeclared sdk names = %v", names)
	}
}
