// Port of DSH packages/subagent/subagent/tests/structured.spec.ts (985 lines).
//
// Every case runs the real agent loop with a real child: the scripted adapter
// emits a real `structured_output` tool call, so the scoped registration, the
// two-phase capture, the terminal guard and the result assembly all execute.

package subagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// toolCallChunks scripts one assistant response that calls a tool and ends the
// step.
func toolCallChunks(id, name, arguments string) []llm.StreamChunk {
	callID := llm.ToolCallID(id)
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(0, callID, &name, arguments),
		llm.BlockEndChunk(0, llm.ToolCallBlock(callID, name, arguments)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 8, OutputTokens: 4}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
}

// objectSchema builds one object-rooted schema for a structured run.
func objectSchema(t *testing.T, body string) *tools.ObjectJsonSchema {
	t.Helper()
	schema, err := tools.AssertObjectJsonSchema(json.RawMessage(body))
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	return schema
}

// allUserText joins every user-role text of one request: the child's task
// message plus any runtime-context snapshot that follows it.
func allUserText(options *llm.GenerateOptions) string {
	var builder strings.Builder
	for _, message := range options.Messages {
		if message.Role != llm.RoleUser {
			continue
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
				builder.WriteByte('\n')
			}
		}
	}
	return builder.String()
}

// itoaTest renders a small ordinal for scripted call ids.
func itoaTest(value int) string {
	if value >= 0 && value < 10 {
		return string(rune('0' + value))
	}
	return strconv.Itoa(value)
}

// childSystemText joins the durable system messages one child logged.
func childSystemText(events []session.SessionEvent) string {
	var builder strings.Builder
	for _, event := range events {
		if event.Type != session.EventSystemMessage {
			continue
		}
		data, err := session.DecodeData[session.SystemMessageData](event)
		if err != nil {
			continue
		}
		for _, block := range data.Message.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
			}
		}
	}
	return builder.String()
}

// childRequestTools returns the durable tool schemas of every request header one
// child logged.
func childRequestTools(events []session.SessionEvent) [][]llm.ToolSchema {
	declared := [][]llm.ToolSchema{}
	for _, event := range events {
		if event.Type != session.EventRequestHeader {
			continue
		}
		data, err := session.DecodeData[session.RequestHeaderData](event)
		if err != nil {
			continue
		}
		declared = append(declared, data.Header.Tools)
	}
	return declared
}

// schemaNames lists the declared tool names of one request header.
func schemaNames(schemas []llm.ToolSchema) []string {
	names := make([]string, 0, len(schemas))
	for _, schema := range schemas {
		names = append(names, schema.Name)
	}
	return names
}

// toolSchemaNamed finds one declared tool schema.
func toolSchemaNamed(schemas []llm.ToolSchema, name string) *llm.ToolSchema {
	for index := range schemas {
		if schemas[index].Name == name {
			return &schemas[index]
		}
	}
	return nil
}

// TestStructuredCaptureSurfacesTheResult is the base contract: a valid capture
// becomes result.structured and the child completes.
func TestStructuredCaptureSurfacesTheResult(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-1", t.TempDir())
	schema := objectSchema(t, `{"type":"object","properties":{"verdict":{"type":"string"}},"required":["verdict"],"additionalProperties":false}`)
	h.adapter.steps = [][]llm.StreamChunk{
		toolCallChunks("call-1", subagent.STRUCTURED_OUTPUT_TOOL, `{"verdict":"approve"}`),
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "review", Prompt: []llm.ContentBlock{llm.TextBlock("review it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		OutputSchema: schema,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || !result.HasStructured {
		t.Fatalf("result = %+v", result)
	}
	captured, ok := result.Structured.(map[string]any)
	if !ok || captured["verdict"] != "approve" {
		t.Fatalf("structured = %#v", result.Structured)
	}
	// The child's durable request header declared the tool with ITS schema, and
	// the trailing instruction rode the same request's system text.
	_, events := h.openStored(t, started.ChildID)
	declared := childRequestTools(events)
	if len(declared) == 0 {
		t.Fatalf("the child logged no request header: %v", eventTypesOf(events))
	}
	declaredSchema := toolSchemaNamed(declared[0], subagent.STRUCTURED_OUTPUT_TOOL)
	if declaredSchema == nil {
		t.Fatalf("the capture tool is missing from %v", schemaNames(declared[0]))
	}
	if !strings.Contains(string(declaredSchema.Parameters), `"verdict"`) {
		t.Fatalf("parameters = %s", declaredSchema.Parameters)
	}
	if system := childSystemText(events); !strings.Contains(system, subagent.STRUCTURED_OUTPUT_INSTRUCTION) {
		t.Fatalf("the structured instruction is missing from the child request: %q", system)
	}
}

// TestStructuredInvalidArgsIsRetriedInTheTurn proves a schema violation is an
// INVALID_ARGS tool error the model can retry within the same turn.
func TestStructuredInvalidArgsIsRetriedInTheTurn(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-2", t.TempDir())
	schema := objectSchema(t, `{"type":"object","properties":{"verdict":{"type":"string"}},"required":["verdict"],"additionalProperties":false}`)
	h.adapter.steps = [][]llm.StreamChunk{
		// Missing the required `verdict`.
		toolCallChunks("call-1", subagent.STRUCTURED_OUTPUT_TOOL, `{}`),
		toolCallChunks("call-2", subagent.STRUCTURED_OUTPUT_TOOL, `{"verdict":"reject"}`),
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "review", Prompt: []llm.ContentBlock{llm.TextBlock("review it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		OutputSchema: schema,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !result.HasStructured || result.StopReason != subagent.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if captured, _ := result.Structured.(map[string]any); captured["verdict"] != "reject" {
		t.Fatalf("structured = %#v", result.Structured)
	}
	if h.adapter.Calls() < 2 {
		t.Fatalf("the model was never retried (calls=%d)", h.adapter.Calls())
	}
	// The first attempt's failure is an isError tool result in the child log.
	_, events := h.openStored(t, started.ChildID)
	found := false
	for _, event := range events {
		if event.Type != session.EventToolResult {
			continue
		}
		data, err := session.DecodeData[map[string]any](event)
		if err != nil {
			continue
		}
		if data["error"] != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("no failing tool result in the child log: %v", eventTypesOf(events))
	}
}

// TestStructuredCleanFinishWithoutCaptureIsAnError proves the deliberate rule:
// a plain answer for a structured run fails instead of re-prompting.
func TestStructuredCleanFinishWithoutCaptureIsAnError(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-3", t.TempDir())
	schema := objectSchema(t, `{"type":"object","properties":{"verdict":{"type":"string"}},"required":["verdict"],"additionalProperties":false}`)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("I would rather explain.")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "review", Prompt: []llm.ContentBlock{llm.TextBlock("review it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		OutputSchema: schema,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := started.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if result.HasStructured {
		t.Fatalf("structured = %#v", result.Structured)
	}
	if result.StopReason != subagent.StopError {
		t.Fatalf("stop = %q (a captureless structured run must fail)", result.StopReason)
	}
	if h.adapter.Calls() != 1 {
		t.Fatalf("a captureless finish must not be re-prompted (calls=%d)", h.adapter.Calls())
	}
}

// TestStructuredSchemaMustBeObjectRooted proves an unsupported schema fails
// loud before any child exists.
func TestStructuredSchemaMustBeObjectRooted(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-4", t.TempDir())
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "review", Prompt: []llm.ContentBlock{llm.TextBlock("review it")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		OutputSchema: &tools.JsonSchemaNode{Type: tools.SchemaArray, Items: &tools.JsonSchemaNode{Type: tools.SchemaString}},
	})
	if err == nil {
		t.Fatal("a non-object schema must be rejected")
	}
	if h.adapter.Calls() != 0 {
		t.Fatal("no model call may happen for a rejected schema")
	}
}

// TestPlainAgentNeverSeesTheStructuredTool proves the registration is
// child-scoped: a plain child has no structured tool and no instruction.
func TestPlainAgentNeverSeesTheStructuredTool(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-5", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("plain done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "plain", Prompt: []llm.ContentBlock{llm.TextBlock("just answer")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, events := h.openStored(t, started.ChildID)
	declared := childRequestTools(events)
	if len(declared) == 0 {
		t.Fatalf("the child logged no request header: %v", eventTypesOf(events))
	}
	for _, schemas := range declared {
		if toolSchemaNamed(schemas, subagent.STRUCTURED_OUTPUT_TOOL) != nil {
			t.Fatalf("a plain child saw the capture tool: %v", schemaNames(schemas))
		}
	}
	if strings.Contains(childSystemText(events), subagent.STRUCTURED_OUTPUT_INSTRUCTION) {
		t.Fatal("a plain child carried the structured instruction")
	}
}

// TestConcurrentStructuredChildrenSeeTheirOwnSchema proves each child registers
// its own schema, so two runs never interfere.
func TestConcurrentStructuredChildrenSeeTheirOwnSchema(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-6", t.TempDir())
	alpha := objectSchema(t, `{"type":"object","properties":{"alpha":{"type":"string"}},"required":["alpha"],"additionalProperties":false}`)
	beta := objectSchema(t, `{"type":"object","properties":{"beta":{"type":"string"}},"required":["beta"],"additionalProperties":false}`)
	// The second child's first attempt uses the FIRST child's shape: it must be
	// an argument error, not an accepted capture. The two children run
	// concurrently, so the script routes by the child's own task text instead of
	// relying on a call order the test cannot fix.
	var mu sync.Mutex
	attempts := map[string]int{}
	h.adapter.setRoute(func(options *llm.GenerateOptions) []llm.StreamChunk {
		prompt := allUserText(options)
		mu.Lock()
		attempts[prompt]++
		attempt := attempts[prompt]
		mu.Unlock()
		switch {
		case strings.Contains(prompt, "alpha task"):
			return toolCallChunks("a-"+itoaTest(attempt), subagent.STRUCTURED_OUTPUT_TOOL, `{"alpha":"one"}`)
		case attempt == 1:
			return toolCallChunks("b-1", subagent.STRUCTURED_OUTPUT_TOOL, `{"alpha":"wrong"}`)
		default:
			return toolCallChunks("b-2", subagent.STRUCTURED_OUTPUT_TOOL, `{"beta":"two"}`)
		}
	})
	t.Cleanup(func() { h.adapter.setRoute(nil) })
	first, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "alpha", Prompt: []llm.ContentBlock{llm.TextBlock("alpha task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		OutputSchema: alpha,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "beta", Prompt: []llm.ContentBlock{llm.TextBlock("beta task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		OutputSchema: beta,
	})
	if err != nil {
		t.Fatal(err)
	}
	firstResult, err := first.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	secondResult, err := second.Result.Wait(waitContext(t, 20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if captured, _ := firstResult.Structured.(map[string]any); captured["alpha"] != "one" {
		t.Fatalf("first structured = %#v", firstResult.Structured)
	}
	if captured, _ := secondResult.Structured.(map[string]any); captured["beta"] != "two" {
		t.Fatalf("second structured = %#v", secondResult.Structured)
	}
	// Each child declared only its own schema, and never the other's.
	checkChildSchema := func(child session.SessionID, own, other string) {
		_, events := h.openStored(t, child)
		declared := childRequestTools(events)
		if len(declared) == 0 {
			t.Fatalf("child %s logged no request header", child)
		}
		seen := false
		for _, schemas := range declared {
			schema := toolSchemaNamed(schemas, subagent.STRUCTURED_OUTPUT_TOOL)
			if schema == nil {
				continue
			}
			parameters := string(schema.Parameters)
			if !strings.Contains(parameters, own) || strings.Contains(parameters, other) {
				t.Fatalf("child %s declared the wrong schema: %s", child, parameters)
			}
			seen = true
		}
		if !seen {
			t.Fatalf("child %s never declared the capture tool", child)
		}
	}
	checkChildSchema(first.ChildID, `"alpha"`, `"beta"`)
	checkChildSchema(second.ChildID, `"beta"`, `"alpha"`)
}

// TestStructuredToolCallWithoutAStructuredRunIsUnknownTool proves the tool does
// not exist for an agent without a structured run.
func TestStructuredToolCallWithoutAStructuredRunIsUnknownTool(t *testing.T) {
	h := compose(t)
	parent := h.createAgent(t, "session-structured-7", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{
		toolCallChunks("p-1", subagent.STRUCTURED_OUTPUT_TOOL, `{"verdict":"approve"}`),
		textChunks("ok"),
	}
	if err := parent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool {
		for _, event := range parent.Session().Events() {
			if event.Type == session.EventToolResult {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("no tool result: %v", eventTypes(parent.Session()))
	}
	unknown := false
	for _, event := range parent.Session().Events() {
		if event.Type != session.EventToolResult {
			continue
		}
		data, err := session.DecodeData[map[string]any](event)
		if err != nil {
			continue
		}
		if data["error"] != nil {
			unknown = true
		}
	}
	if !unknown {
		t.Fatal("calling the capture tool outside a structured run must be an error result")
	}
}

// ensure agent import stays meaningful for the parent helper.
var _ agent.Agent

// ensure errors import stays meaningful.
var _ = errors.New

// ensure sync import stays meaningful.
var _ sync.Mutex
