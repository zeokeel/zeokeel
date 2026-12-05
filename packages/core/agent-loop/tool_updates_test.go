// Port of DSH packages/core/agent-loop/tests/tool-updates.spec.ts: tool
// addition/removal logging, the folded tool history, withdrawn declarations,
// and calls whose registration changed while the model responded.

package agentloop

import (
	"encoding/json"
	"slices"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func namedContentTool(t *testing.T, h *harness, name, description string, bodies *[]string) *cordis.Disposer {
	t.Helper()
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: name, Description: description, Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "object"},
			Render: func(_ json.RawMessage, _ json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("done")}, nil
			},
		},
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) {
			if bodies != nil {
				*bodies = append(*bodies, name+" body")
			}
			return map[string]any{"value": []any{map[string]any{"type": "text", "text": "done"}}}, nil
		},
	}
	disposer, err := h.tools.Register(h.root, definition)
	if err != nil {
		t.Fatal(err)
	}
	return disposer
}

func developerEvents(t *testing.T, s *session.Session) []session.SessionEvent {
	t.Helper()
	return eventsOf(s, session.EventDeveloperMessage)
}

func toolNamesInRequest(request *llm.GenerateOptions) []string {
	names := make([]string, len(request.Tools))
	for i, schema := range request.Tools {
		names[i] = schema.Name
	}
	return names
}

func developerContentOf(request *llm.GenerateOptions) [][]llm.ContentBlock {
	var content [][]llm.ContentBlock
	for _, message := range request.Messages {
		if message.Role == llm.RoleDeveloper {
			content = append(content, message.Content)
		}
	}
	return content
}

func toolResultErrorOf(t *testing.T, s *session.Session, callID string) *session.ToolResultError {
	t.Helper()
	for _, event := range eventsOf(s, session.EventToolResult) {
		data := decode[session.ToolResultData](t, event)
		if data.Message.ToolCallID == llm.ToolCallID(callID) {
			return data.Error
		}
	}
	return nil
}

// multiToolCallChunks is DSH's `toolCalls(...)`: one assistant response calling
// every named tool with empty arguments.
func multiToolCallChunks(names ...string) []llm.StreamChunk {
	var chunks []llm.StreamChunk
	for index, name := range names {
		chunks = append(chunks,
			llm.BlockStartChunk(index, llm.BlockToolCall),
			llm.BlockEndChunk(index, llm.ToolCallBlock(llm.ToolCallID("call-"+name), name, "{}")),
		)
	}
	return append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil))
}

func TestToolUpdatesLogsAdditionsAndRemovals(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(textResponse("ok")), chunksEntry(textResponse("ok")),
		chunksEntry(textResponse("ok")), chunksEntry(textResponse("ok")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "tool-updates", &coreagent.AgentOptions{Provider: "mock", Model: "model"})
	search := namedContentTool(t, h, "search", "search tool", nil)
	send(t, a, "first")
	waitIdle(t, a)
	if got := developerEvents(t, a.Session()); len(got) != 0 {
		t.Fatalf("developer events = %d", len(got))
	}

	namedContentTool(t, h, "fetch", "fetch tool", nil)
	send(t, a, "second")
	waitIdle(t, a)
	developers := developerEvents(t, a.Session())
	headers := eventsOf(a.Session(), session.EventRequestHeader)
	if len(developers) != 1 || len(headers) < 2 {
		t.Fatalf("developers = %d headers = %d", len(developers), len(headers))
	}
	addition := decode[session.DeveloperMessageData](t, developers[0])
	if addition.Turn != 2 || addition.Step != 1 || addition.HeaderSeq == nil || *addition.HeaderSeq != headers[1].Seq {
		t.Fatalf("addition data = %+v", addition)
	}
	if addition.Message.Source.Kind != "tool-registry" || len(addition.Message.Content) != 1 ||
		addition.Message.Content[0].Type != "tool-addition" || addition.Message.Content[0].ToolName != "fetch" {
		t.Fatalf("addition message = %+v", addition.Message)
	}

	search.Dispose()
	send(t, a, "third")
	waitIdle(t, a)
	developers = developerEvents(t, a.Session())
	if len(developers) != 2 {
		t.Fatalf("developers = %d", len(developers))
	}
	removal := decode[session.DeveloperMessageData](t, developers[1])
	if removal.HeaderSeq != nil {
		t.Fatalf("a removal must not bind a header: %+v", removal)
	}
	if len(removal.Message.Content) != 1 || removal.Message.Content[0].Type != "tool-removal" || removal.Message.Content[0].ToolName != "search" {
		t.Fatalf("removal message = %+v", removal.Message)
	}

	send(t, a, "fourth")
	waitIdle(t, a)
	if got := len(developerEvents(t, a.Session())); got != 2 {
		t.Fatalf("developer events = %d", got)
	}
	requests := adapter.Requests()
	if len(requests) != 4 {
		t.Fatalf("requests = %d", len(requests))
	}
	var updateCounts []int
	var requestNames [][]string
	for _, request := range requests {
		count := 0
		if request.ToolHistory != nil {
			count = len(request.ToolHistory.Updates)
		}
		updateCounts = append(updateCounts, count)
		requestNames = append(requestNames, toolNamesInRequest(request))
	}
	if !slices.Equal(updateCounts, []int{0, 1, 2, 2}) {
		t.Fatalf("update counts = %v", updateCounts)
	}
	wantNames := [][]string{{"search"}, {"fetch", "search"}, {"fetch"}, {"fetch"}}
	for index := range wantNames {
		if !slices.Equal(requestNames[index], wantNames[index]) {
			t.Fatalf("request %d tools = %v, want %v", index, requestNames[index], wantNames[index])
		}
	}
	for _, request := range requests {
		if content := developerContentOf(request); len(content) != 0 {
			t.Fatalf("the default route must not inline developer content: %v", content)
		}
		for _, schema := range request.Tools {
			if schema.DeferLoading {
				t.Fatalf("the default route must not defer declarations: %+v", schema)
			}
		}
	}
}

func TestToolUpdatesRejectsACallWithdrawnBeforeTheStep(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("allowed", "conditional", map[string]any{}, "")), chunksEntry(textResponse("done")),
		chunksEntry(toolCallResponse("removed", "conditional", map[string]any{}, "")), chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "withdrawn", &coreagent.AgentOptions{Provider: "mock", Model: "model"})
	offers := tools.NewAgentToolRegistry()
	disposer, err := h.tools.Include(h.root, offers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	calls := 0
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: "conditional", Description: "Available until withdrawn.", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "object"},
			Render: func(_ json.RawMessage, _ json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("done")}, nil
			},
		},
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) {
			calls++
			return map[string]any{"value": []any{map[string]any{"type": "text", "text": "done"}}}, nil
		},
	}
	if _, err := offers.Register(definition); err != nil {
		t.Fatal(err)
	}
	if err := offers.Set(a, []string{"conditional"}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "enabled")
	waitIdle(t, a)
	if err := offers.Set(a, nil); err != nil {
		t.Fatal(err)
	}
	send(t, a, "try the historical name")
	waitIdle(t, a)

	if calls != 1 {
		t.Fatalf("tool calls = %d", calls)
	}
	var requestNames [][]string
	for _, request := range adapter.Requests() {
		requestNames = append(requestNames, toolNamesInRequest(request))
	}
	want := [][]string{{"conditional"}, {"conditional"}, {}, {}}
	for index := range want {
		if !slices.Equal(requestNames[index], want[index]) {
			t.Fatalf("request %d tools = %v, want %v", index, requestNames[index], want[index])
		}
	}
	developers := developerEvents(t, a.Session())
	last := decode[session.DeveloperMessageData](t, developers[len(developers)-1])
	if len(last.Message.Content) != 1 || last.Message.Content[0].Type != "tool-removal" || last.Message.Content[0].ToolName != "conditional" {
		t.Fatalf("removal = %+v", last.Message.Content)
	}
	if failure := toolResultErrorOf(t, a.Session(), "removed"); failure == nil || failure.Code != "UNKNOWN_TOOL" {
		t.Fatalf("withdrawn call error = %+v", failure)
	}
}

func TestToolUpdatesFailsCallsChangedWhileResponding(t *testing.T) {
	var bodies []string
	var disposeRemoved, disposeReplaced *cordis.Disposer
	var h *harness
	adapter := newMockAdapter(
		scriptEntry{compute: func(*llm.GenerateOptions) []llm.StreamChunk {
			// Simulate the registrations changing while the model responds.
			disposeRemoved.Dispose()
			disposeReplaced.Dispose()
			namedContentTool(t, h, "replaced", "replaced tool", &bodies)
			return multiToolCallChunks("removed", "replaced", "kept")
		}},
		chunksEntry(textResponse("done")),
	)
	h = newHarness(t, adapter, nil)
	disposeRemoved = namedContentTool(t, h, "removed", "removed tool", &bodies)
	disposeReplaced = namedContentTool(t, h, "replaced", "replaced tool", &bodies)
	namedContentTool(t, h, "kept", "kept tool", &bodies)
	a := h.create(t, "changed-while-responding", &coreagent.AgentOptions{Provider: "mock", Model: "model"})
	send(t, a, "call while registrations change")
	waitIdle(t, a)

	if !slices.Equal(bodies, []string{"kept body"}) {
		t.Fatalf("tool bodies = %v", bodies)
	}
	for _, callID := range []string{"call-removed", "call-replaced"} {
		if failure := toolResultErrorOf(t, a.Session(), callID); failure == nil || failure.Code != "UNKNOWN_TOOL" {
			t.Fatalf("%s error = %+v", callID, failure)
		}
	}
	if failure := toolResultErrorOf(t, a.Session(), "call-kept"); failure != nil {
		t.Fatalf("kept call failed: %+v", failure)
	}
	first := toolNamesInRequest(adapter.Requests()[0])
	slices.Sort(first)
	if !slices.Equal(first, []string{"kept", "removed", "replaced"}) {
		t.Fatalf("first request tools = %v", first)
	}
	second := toolNamesInRequest(adapter.Requests()[1])
	slices.Sort(second)
	if !slices.Equal(second, []string{"kept", "replaced"}) {
		t.Fatalf("second request tools = %v", second)
	}
	step, err := tools.CaptureToolStep(h.tools, a)
	if err != nil {
		t.Fatal(err)
	}
	if got := step.DeclaredNames(); !slices.Equal(got, []string{"kept", "replaced"}) {
		t.Fatalf("captured declarations = %v", got)
	}
}
