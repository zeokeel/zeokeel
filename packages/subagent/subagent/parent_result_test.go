// Port of DSH packages/subagent/subagent/tests/parent-result.spec.ts.
//
// Parent result delivery is independent of a local child's messaging tool: a
// caller-created local child with `delivery: parent` always reports its closing
// answer (or its structured result) to the parent, whether or not the child
// could have messaged it itself.

package subagent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	toolsubagentcontrol "github.com/zeokeel/zeokeel/packages/subagent/tool-subagent-control"
)

// requestUserMessages lists the user-role messages of one model request.
func requestUserMessages(options *llm.GenerateOptions) []llm.Message {
	messages := []llm.Message{}
	for _, message := range options.Messages {
		if message.Role == llm.RoleUser {
			messages = append(messages, message)
		}
	}
	return messages
}

// requestHasTool reports whether one request declared a tool schema.
func requestHasTool(options *llm.GenerateOptions, name string) bool {
	for _, schema := range options.Tools {
		if schema.Name == name {
			return true
		}
	}
	return false
}

// TestParentResultReturnsTheClosingAnswer proves the parent receives the
// child's closing answer as its settlement notice, with or without the child's
// `send_message` tool.
func TestParentResultReturnsTheClosingAnswer(t *testing.T) {
	for _, availability := range []string{"absent", "unused"} {
		t.Run(availability, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			if availability != "absent" {
				mount(t, h.root, &toolsubagentcontrol.Plugin{}, nil)
			}
			parent := h.createAgent(t, session.SessionID("session-parent-result-"+sessionIDSuffix(availability)), t.TempDir())
			h.adapter.steps = [][]llm.StreamChunk{textChunks("CHILD_RESULT_42"), textChunks("Parent received the answer.")}
			started, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "Compute the answer",
				Prompt: []llm.ContentBlock{llm.TextBlock("Find the answer.")},
				Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = started.Dispose() })
			if _, err := h.runtime.WaitForTreeWork(parent); err != nil {
				t.Fatal(err)
			}
			// The notice wakes the parent's own turn; wait for that request
			// instead of assuming it already started.
			if !waitFor(t, 20*time.Second, func() bool { return len(h.adapter.snapshot()) >= 2 }) {
				t.Fatalf("the parent never ran its notice turn (requests=%d)", len(h.adapter.snapshot()))
			}
			if err := parent.WhenIdle(waitContext(t, 20*time.Second)); err != nil {
				t.Fatalf("parent idle: %v", err)
			}
			requests := h.adapter.snapshot()
			if len(requests) != 2 {
				t.Fatalf("model requests = %d, want 2", len(requests))
			}
			if got := requestHasTool(requests[0], "send_message"); got != (availability == "unused") {
				t.Fatalf("child send_message tool = %v for %q", got, availability)
			}
			notices := requestUserMessages(requests[1])
			encoded, err := json.Marshal(notices)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(encoded), "CHILD_RESULT_42") {
				t.Fatalf("the notice must carry the closing answer: %s", encoded)
			}
			if !strings.Contains(string(encoded), "Its closing message:") {
				t.Fatalf("the notice must label the closing message: %s", encoded)
			}
		})
	}
}

// TestParentResultDeliversStructuredOutput proves a structured child reports
// its captured value instead of a closing message.
func TestParentResultDeliversStructuredOutput(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	mount(t, h.root, &toolsubagentcontrol.Plugin{}, nil)
	parent := h.createAgent(t, "session-parent-result-structured", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{
		toolCallChunks("structured-answer", "structured_output", `{"answer":42}`),
		textChunks("Parent received the structured answer."),
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "Compute the answer",
		Prompt:       []llm.ContentBlock{llm.TextBlock("Find the answer.")},
		Parent:       parent,
		Signal:       context.Background(),
		Delivery:     subagent.DeliveryParent,
		OutputSchema: objectSchema(t, `{"type":"object","properties":{"answer":{"type":"number"}},"required":["answer"]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = started.Dispose() })
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := parent.WhenIdle(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("parent idle: %v", err)
	}
	requests := h.adapter.snapshot()
	if len(requests) < 2 {
		t.Fatalf("model requests = %d", len(requests))
	}
	if !requestHasTool(requests[0], "send_message") {
		t.Fatal("a mounted control tool is visible to the child")
	}
	notices := requestUserMessages(requests[1])
	encoded, err := json.Marshal(notices)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range notices {
		for _, block := range message.Content {
			if block.Type == llm.BlockText && block.Text == `Structured result: {"answer":42}` {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the structured result block is missing: %s", encoded)
	}
	if strings.Contains(string(encoded), "Its closing message:") {
		t.Fatalf("a structured result replaces the closing message: %s", encoded)
	}
}

// sessionIDSuffix keeps one subtest's session id distinct.
func sessionIDSuffix(value string) string {
	if value == "absent" {
		return "a"
	}
	return "u"
}
