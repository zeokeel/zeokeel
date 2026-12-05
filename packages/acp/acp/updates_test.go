// Port of DSH packages/acp/acp/tests/updates.spec.ts.
//
// Standard ACP update projection from committed session events.

package acp

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// assistantEvent appends one committed assistant message to a scratch session
// and returns its durable event.
func assistantEvent(t *testing.T, h *acpHarness, data session.AssistantMessageData) session.SessionEvent {
	t.Helper()
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	agent := h.agent(id)
	if _, err := agent.Session().Append(session.EventAssistantMessage, data, &session.SurfaceIntent{}); err != nil {
		t.Fatalf("append assistant/message: %v", err)
	}
	events := agent.Session().Events()
	return events[len(events)-1]
}

// TestUpdatesOmitEmptyReasoningUnsupportedBlocksAndAbsentUsage is DSH's `omits
// empty reasoning, unsupported assistant blocks, and absent usage`.
func TestUpdatesOmitEmptyReasoningUnsupportedBlocksAndAbsentUsage(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	event := assistantEvent(t, h, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{
			llm.ReasoningBlock(""),
			llm.TextBlock("visible"),
			llm.TextBlock(""),
			llm.FileBlock(llm.FileAttachmentRef{
				AttachmentID: attachment.AttachmentID("sha256:" + repeatString("b", 64)), Name: "a.txt", Bytes: 1,
			}),
		}, llm.AssistantProviderMetadata{}),
	})
	updates, err := AssistantUpdates(h.root, h.agent(sessionIDOf(t, h)).Session(), event)
	if err != nil {
		t.Fatalf("assistant updates: %v", err)
	}
	if len(updates) != 1 {
		t.Fatalf("updates = %+v", updates)
	}
	if updates[0].SessionUpdate != UpdateAgentMessageChunk {
		t.Fatalf("variant = %q", updates[0].SessionUpdate)
	}
	content, _ := updates[0].Content.(ACPTextContent)
	if content.Text != "visible" {
		t.Fatalf("content = %+v", updates[0].Content)
	}
}

// TestUpdatesRequireBothMeasuredUsageAndContextCapacity is DSH's `requires both
// measured usage and context capacity`.
func TestUpdatesRequireBothMeasuredUsageAndContextCapacity(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	usage := llm.TokenUsage{InputTokens: 5, OutputTokens: 3}
	event := assistantEvent(t, h, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("x")}, llm.AssistantProviderMetadata{}),
		Usage:   &usage,
	})
	sess := h.agent(sessionIDOf(t, h)).Session()
	// No token meter is mounted and no request header recorded a capacity, so
	// neither fact set is complete.
	if _, ok := UsageUpdate(h.root, sess, mustAssistantData(t, event)); ok {
		t.Fatal("a usage update was projected without measured usage and capacity")
	}
	updates, err := AssistantUpdates(h.root, sess, event)
	if err != nil {
		t.Fatalf("assistant updates: %v", err)
	}
	for _, update := range updates {
		if update.SessionUpdate == UpdateUsage {
			t.Fatalf("unexpected usage update: %+v", update)
		}
	}
}

// TestUpdatesPreserveMalformedToolInputAndProjectAFailedResult is DSH's
// `preserves malformed tool input and projects a failed result without hidden
// content`.
func TestUpdatesPreserveMalformedToolInputAndProjectAFailedResult(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	h.client.initialize()
	id := h.client.newSession(h.workspace)
	sess := h.agent(id).Session()

	if _, err := sess.Append(session.EventToolCall, session.ToolCallData{
		Turn: 1, Step: 1, CallID: "call-1", Name: "bash", Arguments: "not json",
	}, nil); err != nil {
		t.Fatalf("append tool/call: %v", err)
	}
	events := sess.Events()
	started, err := ToolCallUpdate(events[len(events)-1])
	if err != nil {
		t.Fatalf("tool call update: %v", err)
	}
	if started.SessionUpdate != UpdateToolCall || started.ToolCallID != "call-1" ||
		started.Title != "bash" || started.Kind != "other" || started.Status != "in_progress" {
		t.Fatalf("tool call update = %+v", started)
	}
	if raw, ok := started.RawInput.(string); !ok || raw != "not json" {
		t.Fatalf("rawInput = %#v", started.RawInput)
	}

	failed := true
	if _, err := sess.Append(session.EventToolResult, session.ToolResultData{
		Turn: 1, Step: 1,
		Message: llm.Message{
			ID:         "msg-1",
			Role:       llm.RoleTool,
			ToolCallID: "call-1",
			Content:    []llm.ContentBlock{llm.TextBlock("boom")},
			IsError:    &failed,
		},
	}, &session.SurfaceIntent{}); err != nil {
		t.Fatalf("append tool/result: %v", err)
	}
	events = sess.Events()
	finished, err := ToolResultUpdate(h.root, events[len(events)-1])
	if err != nil {
		t.Fatalf("tool result update: %v", err)
	}
	if finished.SessionUpdate != UpdateToolCallUpdate || finished.ToolCallID != "call-1" {
		t.Fatalf("tool result update = %+v", finished)
	}
	if finished.Status != "failed" {
		t.Fatalf("status = %q", finished.Status)
	}
	content, _ := finished.Content.([]any)
	if len(content) != 1 {
		t.Fatalf("content = %+v", finished.Content)
	}
	entry, _ := content[0].(map[string]any)
	nested, _ := entry["content"].(ACPTextContent)
	if entry["type"] != "content" || nested.Text != "boom" {
		t.Fatalf("content entry = %+v", entry)
	}
}

// mustAssistantData decodes one assistant/message event.
func mustAssistantData(t *testing.T, event session.SessionEvent) session.AssistantMessageData {
	t.Helper()
	var data session.AssistantMessageData
	if err := event.DecodeData(&data); err != nil {
		t.Fatalf("decode assistant/message: %v", err)
	}
	return data
}

// sessionIDOf returns the single live session id of the harness.
func sessionIDOf(t *testing.T, h *acpHarness) string {
	t.Helper()
	for id := range h.liveSessions() {
		return id
	}
	t.Fatal("no live session")
	return ""
}
