// Port of DSH packages/core/agent-loop/tests/tool-order.spec.ts.

package agentloop

import (
	"slices"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// toolOrderHarness builds the standard harness with a system-prompt config.
func toolOrderHarness(t *testing.T, adapter *mockAdapter, toolOrder []any) *harness {
	t.Helper()
	config := map[string]any{"personaPrefix": "stable base"}
	if toolOrder != nil {
		config["toolOrder"] = toolOrder
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return newHarnessWithPromptConfig(t, root, adapter, nil, config)
}

func registerNamedTool(t *testing.T, h *harness, name string) {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: name, Description: "the " + name + " tool",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) { return name, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, tool); err != nil {
		t.Fatal(err)
	}
}

func runToolOrderTurn(t *testing.T, registrationOrder []string, toolOrder []any) (*harness, *ReactLoopAgent) {
	t.Helper()
	adapter := newMockAdapter(chunksEntry(textResponse("done")))
	h := toolOrderHarness(t, adapter, toolOrder)
	for _, name := range registrationOrder {
		registerNamedTool(t, h, name)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	return h, a
}

func headerToolNames(t *testing.T, s *session.Session) []string {
	t.Helper()
	header := session.FoldRequestHeader(s.Events(), nil)
	if header == nil {
		return nil
	}
	names := make([]string, len(header.Tools))
	for i, tool := range header.Tools {
		names[i] = tool.Name
	}
	return names
}

func requestToolNames(options *llm.GenerateOptions) []string {
	names := make([]string, len(options.Tools))
	for i, tool := range options.Tools {
		names[i] = tool.Name
	}
	return names
}

func TestToolOrderLogsCanonicalOrderNotRegistrationOrder(t *testing.T) {
	h, a := runToolOrderTurn(t, []string{"zulu", "alpha", "mike"}, nil)
	want := []string{"alpha", "mike", "zulu"}
	if got := headerToolNames(t, a.Session()); !slices.Equal(got, want) {
		t.Fatalf("header tools = %v", got)
	}
	requests := h.adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := requestToolNames(requests[0]); !slices.Equal(got, want) {
		t.Fatalf("request tools = %v", got)
	}
	if session.SessionID(requests[0].SessionID) != a.ID() {
		t.Fatalf("session id = %q", requests[0].SessionID)
	}
}

func TestToolOrderIsIndependentOfRegistrationOrder(t *testing.T) {
	_, first := runToolOrderTurn(t, []string{"alpha", "mike", "zulu"}, nil)
	_, second := runToolOrderTurn(t, []string{"zulu", "mike", "alpha"}, nil)
	want := headerToolNames(t, first.Session())
	got := headerToolNames(t, second.Session())
	if !slices.Equal(got, want) || !slices.Equal(got, []string{"alpha", "mike", "zulu"}) {
		t.Fatalf("first %v, second %v", want, got)
	}
}

func TestToolOrderHonorsConfiguredToolOrder(t *testing.T) {
	h, a := runToolOrderTurn(t, []string{"alpha", "zulu", "mike"},
		[]any{"zulu", systemprompt.ToolOrderRest})
	want := []string{"zulu", "alpha", "mike"}
	if got := headerToolNames(t, a.Session()); !slices.Equal(got, want) {
		t.Fatalf("header tools = %v", got)
	}
	requests := h.adapter.Requests()
	if len(requests) != 1 || !slices.Equal(requestToolNames(requests[0]), want) {
		t.Fatalf("request tools = %v", requestToolNames(requests[0]))
	}
}

func TestToolOrderClosesANoStepTurnForAnUnregisteredTool(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("never sent")))
	h := toolOrderHarness(t, adapter, []any{"ghost", systemprompt.ToolOrderRest})
	registerNamedTool(t, h, "alpha")
	a := h.create(t, "a1", nil)
	send(t, a, "go")
	waitIdle(t, a)
	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests = %d", got)
	}
	if header := session.FoldRequestHeader(a.Session().Events(), nil); header != nil {
		t.Fatalf("header = %+v", header)
	}
	types := eventTypes(a.Session())
	if !slices.Contains(types, session.EventTurnStart) || !slices.Contains(types, session.EventTurnEnd) {
		t.Fatalf("types = %v", types)
	}
	if slices.Contains(types, session.EventStepStart) || slices.Contains(types, session.EventStepEnd) {
		t.Fatalf("the failing assembly must not open a step: %v", types)
	}
}
