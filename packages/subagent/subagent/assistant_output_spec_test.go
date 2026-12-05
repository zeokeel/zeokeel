// Port of DSH packages/subagent/subagent/tests/assistant-output.spec.ts.
//
// The canonical final-output selection rule: the last non-empty assistant
// message wins, otherwise the accumulated streamed text, independent of the
// run's stop reason.

package subagent

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// outputMessage builds one `assistant/message` event.
func outputMessage(t *testing.T, content []llm.ContentBlock) session.SessionEvent {
	t.Helper()
	return session.SessionEvent{Type: session.EventAssistantMessage, Data: toJSONValue(t, session.AssistantMessageData{
		Turn: 1, Step: 1, Message: llm.Message{Role: llm.RoleAssistant, Content: content},
		Stream: []llm.AssistantStreamRecord{},
	})}
}

// outputDelta builds one `assistant/attempt` event carrying a text or
// reasoning delta run.
func outputDelta(t *testing.T, recordType, text string) session.SessionEvent {
	t.Helper()
	return session.SessionEvent{Type: session.EventAssistantAttempt, Data: toJSONValue(t, session.AssistantAttemptData{
		Turn: 1, Step: 1,
		Stream: []llm.AssistantStreamRecord{{Type: recordType, Texts: []string{text}}},
	})}
}

// outputToolResult builds one `tool/result` event with text content.
func outputToolResult(t *testing.T, text string) session.SessionEvent {
	t.Helper()
	return session.SessionEvent{Type: session.EventToolResult, Data: toJSONValue(t, map[string]any{
		"message": map[string]any{
			"role": "tool", "toolCallId": "call-1",
			"content": []any{map[string]any{"type": "text", "text": text}},
			"isError": false,
		},
	})}
}

// textOfOutput joins one selected output's text blocks.
func textOfOutput(output []llm.ContentBlock) string {
	joined := ""
	for _, block := range output {
		if block.Type == llm.BlockText {
			joined += block.Text
		}
	}
	return joined
}

// TestFinalAssistantOutputSelectsTheLastNonEmptyMessage proves a later empty
// usage-only message does not replace earlier output.
func TestFinalAssistantOutputSelectsTheLastNonEmptyMessage(t *testing.T) {
	events := []session.SessionEvent{
		outputMessage(t, []llm.ContentBlock{llm.TextBlock("step one")}),
		outputMessage(t, []llm.ContentBlock{llm.TextBlock("step two")}),
		outputMessage(t, nil),
	}
	output := FinalAssistantOutput(events)
	if len(output) != 1 || output[0].Text != "step two" {
		t.Fatalf("output = %+v", output)
	}
}

// TestFinalAssistantOutputPrefersAMessageOverStreamedText proves a non-empty
// message wins over text streamed before and after it.
func TestFinalAssistantOutputPrefersAMessageOverStreamedText(t *testing.T) {
	events := []session.SessionEvent{
		outputDelta(t, llm.RecordTextChunks, "earlier partial"),
		outputMessage(t, []llm.ContentBlock{llm.TextBlock("complete answer")}),
		outputDelta(t, llm.RecordTextChunks, "later partial"),
		outputMessage(t, nil),
	}
	output := FinalAssistantOutput(events)
	if len(output) != 1 || output[0].Text != "complete answer" {
		t.Fatalf("output = %+v", output)
	}
}

// TestFinalAssistantOutputTreatsAReasoningOnlyMessageAsNonEmpty proves textless
// assistant content still counts as the selected message.
func TestFinalAssistantOutputTreatsAReasoningOnlyMessageAsNonEmpty(t *testing.T) {
	content := []llm.ContentBlock{llm.ReasoningBlock("complete reasoning")}
	events := []session.SessionEvent{
		outputDelta(t, llm.RecordTextChunks, "streamed text"),
		outputMessage(t, content),
		outputDelta(t, llm.RecordTextChunks, "later partial"),
	}
	output := FinalAssistantOutput(events)
	if len(output) != 1 || output[0].Type != llm.BlockReasoning || output[0].Text != "complete reasoning" {
		t.Fatalf("output = %+v", output)
	}
}

// TestFinalAssistantOutputFallsBackToTextOnly proves reasoning and tool-result
// content never joins the streamed fallback.
func TestFinalAssistantOutputFallsBackToTextOnly(t *testing.T) {
	events := []session.SessionEvent{
		outputDelta(t, llm.RecordReasoningChunks, "thinking"),
		outputDelta(t, llm.RecordTextChunks, "partial "),
		outputToolResult(t, "tool output"),
		outputDelta(t, llm.RecordTextChunks, "answer"),
		outputMessage(t, nil),
	}
	output := FinalAssistantOutput(events)
	if len(output) != 1 || output[0].Text != "partial answer" {
		t.Fatalf("output = %+v", output)
	}
}

// TestFinalAssistantOutputIsUndefinedWithoutOutput proves an epoch with neither
// messages nor text selects nothing.
func TestFinalAssistantOutputIsUndefinedWithoutOutput(t *testing.T) {
	if output := FinalAssistantOutput(nil); output != nil {
		t.Fatalf("empty events = %+v", output)
	}
	if output := FinalAssistantOutput([]session.SessionEvent{
		outputDelta(t, llm.RecordReasoningChunks, "thinking"),
		outputMessage(t, nil),
	}); output != nil {
		t.Fatalf("reasoning-only events = %+v", output)
	}
}

// TestAssistantOutputFoldFoldsRawTextPieces proves the ACP chunk transport's
// text pieces share the one streamed fallback.
func TestAssistantOutputFoldFoldsRawTextPieces(t *testing.T) {
	fold := &AssistantOutputFold{}
	fold.PushText("partial ")
	fold.PushText("")
	fold.PushText("answer")
	if output := fold.Collect(); len(output) != 1 || output[0].Text != "partial answer" {
		t.Fatalf("output = %+v", output)
	}
}

// TestAssistantOutputFoldKeepsTheSelectedMessage proves text pushed after a
// selected message is ignored.
func TestAssistantOutputFoldKeepsTheSelectedMessage(t *testing.T) {
	fold := &AssistantOutputFold{}
	fold.PushText("partial")
	fold.Push(outputMessage(t, []llm.ContentBlock{llm.TextBlock("complete answer")}))
	fold.PushText(" late text")
	if output := fold.Collect(); len(output) != 1 || output[0].Text != "complete answer" {
		t.Fatalf("output = %+v", output)
	}
}

// TestAssistantOutputFoldCollectsNothingUntilOutput proves a fresh fold selects
// nothing.
func TestAssistantOutputFoldCollectsNothingUntilOutput(t *testing.T) {
	fold := &AssistantOutputFold{}
	if output := fold.Collect(); output != nil {
		t.Fatalf("fresh fold = %+v", output)
	}
	fold.PushText("")
	if output := fold.Collect(); output != nil {
		t.Fatalf("empty text = %+v", output)
	}
	if fold.Failure() != nil {
		t.Fatalf("a readable fold reports no failure: %v", fold.Failure())
	}
}
