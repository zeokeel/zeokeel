package toolregistrynative

import (
	"context"
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func TestInstallsANativeRootThatOffersRegisteredTools(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	service, _ := cordis.Get(root, tools.Key)
	if _, err := service.GetAll(nil); err == nil {
		t.Fatal("expected no root before mounting")
	}
	fiber := mount(t, root, Plugin{}, nil)
	tool := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: "noop", Description: "n", Parameters: []byte(`{"type":"object","properties":{}}`)},
		Execute:    func(json.RawMessage, *tools.ToolExecution) (any, error) { return "ok", nil },
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "string"},
			Render: func(_, value json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock(string(value))}, nil
			},
		},
	}
	if _, err := service.Register(root, tool); err != nil {
		t.Fatal(err)
	}
	batch, err := service.Execute(tools.ToolBatchInput{Signal: context.Background(), Calls: []llm.ContentBlock{{Type: "tool-call", ID: "c1", Name: "noop", Arguments: "{}"}}})
	if err != nil || batch.Results[0].Result.IsError {
		t.Fatal(batch, err)
	}
	if second, err := root.Plugin(Plugin{}, nil); err == nil && second.State() == cordis.Active {
		t.Fatal("a second root in the same scope must fail its activation")
	}
	_ = fiber.Dispose()
	if _, err := service.GetAll(nil); err == nil {
		t.Fatal("unloaded root must leave the selection unavailable")
	}
}
