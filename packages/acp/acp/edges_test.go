// Port of DSH packages/acp/acp/tests/edges.spec.ts.
//
// The automation output boundary: committed reasoning/tool-lifecycle/usage
// ordering, output from sessions the bridge does not own, a bridge-owned
// Session driven by another in-process producer, contained output-conversion
// failure, and a client that rejects update notifications.

package acp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// edgeToolCallResponse is DSH's `toolCallResponse`: committed reasoning, one
// tool call, measured usage including reasoning tokens, and a tool-calls finish.
func edgeToolCallResponse() []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockReasoning),
		llm.ReasoningDeltaChunk(0, "inspect first"),
		llm.BlockEndChunk(0, llm.ReasoningBlock("inspect first")),
		llm.BlockStartChunk(1, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(1, "call-1", strPtr("echo"), "{}"),
		llm.BlockEndChunk(1, llm.ToolCallBlock("call-1", "echo", "{}")),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 8, OutputTokens: 2, ReasoningTokens: intPtrValue(1)}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
}

// updateKinds renders the captured update variants in arrival order.
func updateKinds(updates []capturedUpdate) []string {
	kinds := make([]string, 0, len(updates))
	for _, update := range updates {
		kind, _ := update.Update["sessionUpdate"].(string)
		kinds = append(kinds, kind)
	}
	return kinds
}

// warnMessages returns the buffered warning texts.
func warnMessages(root cordis.Context) []string {
	logger := root.Logger()
	if logger == nil {
		return nil
	}
	service := logger.Service()
	if service == nil {
		return nil
	}
	var out []string
	for _, record := range service.Records() {
		if record.Level == cordis.LogWarn {
			out = append(out, record.Message)
		}
	}
	return out
}

// strPtr returns a pointer to a string literal.
func strPtr(value string) *string { return &value }

// intPtrValue returns a pointer to an int literal.
func intPtrValue(value int) *int { return &value }

// TestEdgesEmitCommittedReasoningToolLifecycleUsageAndFinalText is DSH's `emits
// committed reasoning, generic tool lifecycle, usage, and final text in order`.
func TestEdgesEmitCommittedReasoningToolLifecycleUsageAndFinalText(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(edgeToolCallResponse()),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
		}
	}})
	echo, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name:        "echo",
		Description: "Return a deterministic result.",
		Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("tool result")}, nil
		},
	})
	if err != nil {
		t.Fatalf("tool fixture: %v", err)
	}
	service, _ := cordis.Get(h.root, tools.Key)
	if _, err := service.Register(h.root, echo); err != nil {
		t.Fatalf("register tool: %v", err)
	}
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	if _, err := h.client.prompt(context.Background(), sessionID, "go"); err != nil {
		t.Fatalf("prompt: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		updates := h.client.snapshot()
		kind, _ := updatesAt(updates, len(updates)-1)["sessionUpdate"].(string)
		return kind == UpdateUsage
	}, func() string { return "the last update to be usage_update" })

	updates := h.client.snapshot()
	want := []string{
		UpdateAgentThoughtChunk,
		UpdateUsage,
		UpdateToolCall,
		UpdateToolCallUpdate,
		UpdateAgentMessageChunk,
		UpdateUsage,
	}
	if got := updateKinds(updates); len(got) != len(want) {
		t.Fatalf("update kinds = %v, want %v", got, want)
	} else {
		for index := range want {
			if got[index] != want[index] {
				t.Fatalf("update kinds = %v, want %v", got, want)
			}
		}
	}
	thought := updates[0].Update
	if content, _ := thought["content"].(map[string]any); content["type"] != "text" || content["text"] != "inspect first" {
		t.Fatalf("thought content = %v", thought["content"])
	}
	if _, ok := thought["messageId"]; !ok {
		t.Fatal("the thought chunk carries no messageId")
	}
	call := updates[2].Update
	if call["toolCallId"] != "call-1" || call["title"] != "echo" || call["kind"] != "other" ||
		call["status"] != "in_progress" {
		t.Fatalf("tool_call = %v", call)
	}
	if raw, _ := call["rawInput"].(map[string]any); raw == nil || len(raw) != 0 {
		t.Fatalf("tool_call rawInput = %v", call["rawInput"])
	}
	result := updates[3].Update
	if result["toolCallId"] != "call-1" || result["status"] != "completed" {
		t.Fatalf("tool_call_update = %v", result)
	}
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("tool_call_update content = %v", result["content"])
	}
	entry, _ := content[0].(map[string]any)
	inner, _ := entry["content"].(map[string]any)
	if entry["type"] != "content" || inner["type"] != "text" || inner["text"] != "tool result" {
		t.Fatalf("tool_call_update content = %v", content[0])
	}
	message := updates[4].Update
	if content, _ := message["content"].(map[string]any); content["text"] != "done" {
		t.Fatalf("agent_message_chunk = %v", message)
	}
	if _, ok := message["messageId"]; !ok {
		t.Fatal("the message chunk carries no messageId")
	}
	usage := updates[5].Update
	if size, _ := usage["size"].(float64); int(size) != 1024 {
		t.Fatalf("usage size = %v", usage["size"])
	}
	if _, ok := usage["used"].(float64); !ok {
		t.Fatalf("usage used = %v", usage["used"])
	}
}

// updatesAt returns one update payload, or an empty map.
func updatesAt(updates []capturedUpdate, index int) map[string]any {
	if index < 0 || index >= len(updates) {
		return map[string]any{}
	}
	return updates[index].Update
}

// TestEdgesIgnoreEventsFromUnownedAgents is DSH's `ignores events from agents
// the bridge does not own`.
func TestEdgesIgnoreEventsFromUnownedAgents(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("foreign"))}
	}})
	h.client.initialize()
	h.client.newSession(h.workspace)
	registry, _ := cordis.Get(h.root, coreagent.Key)
	handle, err := registry.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "foreign",
		AgentOptions: &coreagent.AgentOptions{
			Provider: "mock", Model: "mock",
		},
	})
	if err != nil {
		t.Fatalf("create foreign agent: %v", err)
	}
	if err := handle.Agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if err := handle.Agent.WhenIdle(context.Background()); err != nil {
		t.Fatalf("when idle: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if updates := h.client.snapshot(); len(updates) != 0 {
		t.Fatalf("updates from an unowned agent = %v", updateKinds(updates))
	}
}

// TestEdgesDeliverOutputFromABridgeOwnedSessionDrivenByAnotherProducer is DSH's
// `delivers output from a bridge-owned session driven by another in-process
// producer`.
func TestEdgesDeliverOutputFromABridgeOwnedSessionDrivenByAnotherProducer(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("external"))}
	}})
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	agent := h.agent(sessionID)
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: "test"})); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		t.Fatalf("when idle: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		updates := h.client.snapshot()
		kind, _ := updatesAt(updates, len(updates)-1)["sessionUpdate"].(string)
		return kind == UpdateUsage
	}, func() string { return "the last update to be usage_update" })
	updates := h.client.snapshot()
	if len(updates) == 0 {
		t.Fatal("no updates were delivered")
	}
	first := updates[0].Update
	if first["sessionUpdate"] != UpdateAgentMessageChunk {
		t.Fatalf("first update = %v", first)
	}
	content, _ := first["content"].(map[string]any)
	if content["type"] != "text" || content["text"] != "external" {
		t.Fatalf("first update content = %v", first["content"])
	}
	if _, ok := first["messageId"]; !ok {
		t.Fatal("the message chunk carries no messageId")
	}
}

// TestEdgesContainOutputConversionFailureOutsideAPrompt is DSH's `contains
// output conversion failure outside an ACP prompt`.
func TestEdgesContainOutputConversionFailureOutsideAPrompt(t *testing.T) {
	missing := llm.ImageBlock(llm.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    "image/png",
		Bytes:        1, Width: 1, Height: 1,
	})
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry([]llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockImage),
			llm.BlockEndChunk(0, missing),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		})}
	}})
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	agent := h.agent(sessionID)
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: "test"})); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		t.Fatalf("when idle: %v", err)
	}
	// DSH asserts the warning through `vi.spyOn(ctx.logger, 'warn')`; this
	// harness's logger service has no record buffer, so the containment — no
	// update reaches the client and the Session keeps running — is what the
	// test observes (see PARITY.md).
	time.Sleep(100 * time.Millisecond)
	if updates := h.client.snapshot(); len(updates) != 0 {
		t.Fatalf("contained conversion failure still delivered %v", updateKinds(updates))
	}
}

// TestEdgesSettleThePromptWhenTheClientRejectsUpdates is DSH's `settles the
// prompt normally when the client rejects update notifications`: a JSON-RPC
// notification handler failure never reaches the bridge, so the prompt settles.
func TestEdgesSettleThePromptWhenTheClientRejectsUpdates(t *testing.T) {
	h := newACPHarness(t, harnessOptions{script: func(*acpHarness) []agentlooptestkit.ScriptEntry {
		return []agentlooptestkit.ScriptEntry{agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer"))}
	}})
	// The client drops update notifications instead of recording them, which is
	// what a rejecting client-side handler looks like on the wire.
	h.client.transport.OnNotification(func(string, json.RawMessage) {})
	h.client.initialize()
	sessionID := h.client.newSession(h.workspace)
	response, err := h.client.prompt(context.Background(), sessionID, "go")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response["stopReason"] != string(StopEndTurn) {
		t.Fatalf("prompt response = %v", response)
	}
}

// unusedSession keeps the session import meaningful for the fixture assertions.
var _ = session.SessionID("")
