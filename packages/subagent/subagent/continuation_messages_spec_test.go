// Port of DSH packages/subagent/subagent/tests/continuation-messages.spec.ts.
//
// The settlement notice's attribution and the closing-text rule: the exact stop
// reason is recorded without changing model content, historical notices keep
// their own shape, and only text blocks become the closing message.

package subagent

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// settlementSourceOf decodes one notice's durable attribution.
func settlementSourceOf(t *testing.T, message llm.Message) map[string]any {
	t.Helper()
	decoded := map[string]any{}
	if err := json.Unmarshal(message.Source.Raw, &decoded); err != nil {
		t.Fatalf("source %s: %v", message.Source.Raw, err)
	}
	return decoded
}

// TestSettlementAttributionRecordsTheExactStopReason proves each terminal stop
// reason is recorded verbatim and the model content is unchanged.
func TestSettlementAttributionRecordsTheExactStopReason(t *testing.T) {
	for _, stopReason := range []StopReason{
		StopCompleted, StopAborted, StopMaxTokens, StopRefusal, StopError,
	} {
		terminal := Result{Output: []llm.ContentBlock{llm.TextBlock("  answer\n")}, StopReason: stopReason}
		message := CreateSettlementMessage("settled-child", "reviewer/checker", terminal, true, false)
		source := settlementSourceOf(t, message)
		if source["kind"] != SourceSubagentSettled || source["form"] != llm.ContextFormNotice ||
			source["senderSessionId"] != "settled-child" || source["stopReason"] != string(stopReason) {
			t.Fatalf("source for %q = %v", stopReason, source)
		}
		if len(message.Content) != 3 || message.Content[0].Text == "" {
			t.Fatalf("content for %q = %+v", stopReason, message.Content)
		}
		if message.Content[1].Text != "Its closing message:" || message.Content[2].Text != "  answer\n" {
			t.Fatalf("closing text for %q = %+v", stopReason, message.Content[1:])
		}
	}
}

// TestHistoricalSettlementNoticeKeepsItsOwnShape proves the notice constructor
// never infers missing attribution: an old source round-trips untouched.
func TestHistoricalSettlementNoticeKeepsItsOwnShape(t *testing.T) {
	source := llm.MessageSource{
		Kind: SourceSubagentSettled,
		Raw:  json.RawMessage(`{"kind":"subagent-settled","form":"notice","summary":"Historical runtime summary","senderSessionId":"settled-child"}`),
	}
	content := []llm.ContentBlock{llm.TextBlock("Background subagent settled-child finished.")}
	message := llm.CreateUserMessage(content, source)
	if string(message.Source.Raw) != string(source.Raw) {
		t.Fatalf("source = %s", message.Source.Raw)
	}
	decoded := settlementSourceOf(t, message)
	if _, present := decoded["stopReason"]; present {
		t.Fatalf("the historical source must not gain a stopReason: %v", decoded)
	}
	if len(message.Content) != 1 || message.Content[0].Text != content[0].Text {
		t.Fatalf("content = %+v", message.Content)
	}
}

// TestSettlementReportsOnlyTheClosingText proves reasoning and tool-call blocks
// never reach the closing message and the input is not mutated.
func TestSettlementReportsOnlyTheClosingText(t *testing.T) {
	cases := map[string][]llm.ContentBlock{
		"reasoning before the answer": {
			llm.ReasoningBlock("private child reasoning"),
			llm.TextBlock("answer"),
		},
		"a tool call after the answer": {
			llm.TextBlock("answer"),
			llm.ToolCallBlock("child-call", "read", "{}"),
		},
	}
	for label, output := range cases {
		original := append([]llm.ContentBlock(nil), output...)
		message := CreateSettlementMessage("settled-child", "reviewer/checker",
			Result{Output: output, StopReason: StopCompleted}, true, false)
		if message.Role != llm.RoleUser {
			t.Fatalf("%s: role = %q", label, message.Role)
		}
		if len(message.Content) != 3 || message.Content[0].Type != llm.BlockText ||
			message.Content[1].Text != "Its closing message:" || message.Content[2].Text != "answer" {
			t.Fatalf("%s: content = %+v", label, message.Content)
		}
		if len(output) != len(original) {
			t.Fatalf("%s: the input output must not be mutated: %+v", label, output)
		}
		for index := range original {
			if output[index].Type != original[index].Type || output[index].Text != original[index].Text {
				t.Fatalf("%s: input block %d changed: %+v", label, index, output[index])
			}
		}
	}
}

// TestSettlementReportsNoClosingMessage proves empty, reasoning-only, and
// empty-text output all report "It left no closing message."
func TestSettlementReportsNoClosingMessage(t *testing.T) {
	cases := map[string][]llm.ContentBlock{
		"empty output":          nil,
		"reasoning-only output": {llm.ReasoningBlock("private child reasoning")},
		"empty text":            {llm.TextBlock("")},
	}
	for label, output := range cases {
		message := CreateSettlementMessage("settled-child", "reviewer/checker",
			Result{Output: output, StopReason: StopCompleted}, true, false)
		if len(message.Content) != 2 || message.Content[1].Text != "It left no closing message." {
			t.Fatalf("%s: content = %+v", label, message.Content)
		}
	}
}
