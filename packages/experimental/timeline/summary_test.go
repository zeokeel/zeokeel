// Port of DSH packages/experimental/timeline/tests/summary.spec.ts.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var sumSummary = Summary{Progress: []string{"The planner saves changes after restart."}, Uncertainties: []string{}, UserActions: []string{}}

func sumChunks() []llm.StreamChunk {
	return textChunksOf(stringify(sumSummary))
}

// sumAdapter streams a fixed chunk list and records stream/close order.
type sumAdapter struct {
	mu     sync.Mutex
	chunks []llm.StreamChunk
	events []string
	closed bool
}

func (a *sumAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.events = append(a.events, "stream")
		chunks := a.chunks
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.closed = true
			a.mu.Unlock()
		}()
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (a *sumAdapter) push(event string) {
	a.mu.Lock()
	a.events = append(a.events, event)
	a.mu.Unlock()
}

type sumFixture struct {
	runtime  *llm.LlmRuntime
	adapter  *sumAdapter
	input    summaryInput
	recorded []StoredRequest
	// recordHook, when set, replaces the default record behavior once per call.
	recordHooks []func() error
}

func sumSetup(t *testing.T) *sumFixture {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(ctx, llm.Key)
	adapter := &sumAdapter{chunks: sumChunks()}
	if _, err := runtime.RegisterAdapter(ctx, []string{"fixture"}, adapter); err != nil {
		t.Fatal(err)
	}
	input, err := ParsePluginConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := &reportScheduler{config: liveConfig(input, func() string { return "en-US" })}
	f := &sumFixture{runtime: runtime, adapter: adapter}
	f.input = summaryInput{
		draft: IntervalReport{
			ID: "report-fixture", Level: 0, Start: 0, End: 60000, Policy: "[60000]", Children: []string{},
			Source: "model", ToolCount: 1, Covered: 1, ContextSeq: 0, WorkMs: ptr(60000.0), Summary: sumSummary,
		},
		request:  StoredRequest{Provider: "fixture", Model: "summary", Messages: []llm.Message{}},
		settings: scheduler.settings(),
	}
	f.input.record = func(request StoredRequest) error {
		f.recorded = append(f.recorded, request)
		if len(f.recordHooks) > 0 {
			hook := f.recordHooks[0]
			f.recordHooks = f.recordHooks[1:]
			return hook()
		}
		adapter.push("record")
		return nil
	}
	return f
}

func (f *sumFixture) run() (Summary, error) {
	return summarizeReport(f.runtime, f.input, context.Background())
}

func (f *sumFixture) mustRun(t *testing.T) Summary {
	t.Helper()
	result, err := f.run()
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func sumLastText(t *testing.T, request StoredRequest) string {
	t.Helper()
	if len(request.Messages) == 0 || len(request.Messages[len(request.Messages)-1].Content) == 0 {
		t.Fatal("Missing report question")
	}
	return request.Messages[len(request.Messages)-1].Content[0].Text
}

func sumJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func sumUserText(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

func sumClone(request StoredRequest) StoredRequest {
	clone := request
	clone.Messages = append([]llm.Message{}, request.Messages...)
	clone.Stop = append([]string(nil), request.Stop...)
	return clone
}

func TestSummaryPreservesTheCapturedPrefixAndAppendsGuidanceOnlyToTheReportRequest(t *testing.T) {
	f := sumSetup(t)
	f.input.request.System = ptr("Main system prefix")
	f.input.request.Messages = []llm.Message{
		llm.CreateSystemMessage("Main planning rules\n" + taskLanguageInstruction("en")),
		sumUserText("Check saved work."),
	}
	f.input.settings.SummaryPrompt = "Focus on recovery evidence."
	f.input.settings.LevelPrompts = []string{"Explain any remaining recovery gap."}
	captured := sumClone(f.input.request)
	f.mustRun(t)
	sent := f.recorded[0]
	if *sent.System != *captured.System {
		t.Fatalf("system = %q", *sent.System)
	}
	if !reflect.DeepEqual(sent.Messages[:len(sent.Messages)-1], captured.Messages) {
		t.Fatal("captured prefix changed")
	}
	question := sumLastText(t, sent)
	if !strings.HasPrefix(question, "Write a Timeline report for ") ||
		!strings.Contains(question, "Reporting focus:\nFocus on recovery evidence.") ||
		!strings.Contains(question, "Level guidance:\nExplain any remaining recovery gap.") ||
		strings.Contains(question, "Previous summary") {
		t.Fatalf("question = %q", question)
	}
	// StoredRequest has no tools member: summaries never forward tools.
	if !reflect.DeepEqual(f.input.request, captured) {
		t.Fatal("input request mutated")
	}
}

func TestSummaryIncludesAnOlderReportAsAComparisonBaseline(t *testing.T) {
	f := sumSetup(t)
	previous := Summary{Progress: []string{"The planner opened with the saved plan."}, Uncertainties: []string{}, UserActions: []string{}}
	f.input.previous = &previous
	f.mustRun(t)
	question := sumLastText(t, f.recorded[0])
	if !strings.HasSuffix(question, "Previous summary (for comparison only):\n"+sumJSON(previous)) {
		t.Fatalf("question = %q", question)
	}
}

func TestSummarySetsTheReportLanguageWithoutChangingTheCapturedPrefix(t *testing.T) {
	f := sumSetup(t)
	f.input.request.System = ptr("English main prefix")
	f.input.request.Messages = []llm.Message{llm.CreateSystemMessage("Write in English."), sumUserText("Check saved work.")}
	f.input.settings.Language = "zh-CN"
	captured := sumClone(f.input.request)
	f.mustRun(t)
	sent := f.recorded[0]
	if *sent.System != *captured.System || sent.Purpose != "timeline-report" {
		t.Fatalf("sent = %+v", sent)
	}
	if !strings.Contains(sumLastText(t, sent), "简体中文") {
		t.Fatal("missing language instruction")
	}
	if !reflect.DeepEqual(sent.Messages[1], captured.Messages[1]) || !reflect.DeepEqual(f.input.request, captured) {
		t.Fatal("captured prefix changed")
	}
}

func TestSummarySendsTheReportStyleWithoutALanguageRuleWhenFollowingTheChat(t *testing.T) {
	f := sumSetup(t)
	f.input.settings.Language = "chat"
	f.mustRun(t)
	if !strings.HasSuffix(sumLastText(t, f.recorded[0]), reportStyle) {
		t.Fatal("base question must end with the report style")
	}
	f.input.children = []IntervalReport{f.input.draft}
	f.input.draft.Level, f.input.draft.Children = 1, []string{f.input.draft.ID}
	f.mustRun(t)
	if *f.recorded[1].System != reportStyle {
		t.Fatalf("rollup system = %q", *f.recorded[1].System)
	}
}

func TestSummaryUsesTheLatestCapturedSystemMessage(t *testing.T) {
	f := sumSetup(t)
	f.input.settings.Language = "zh-CN"
	f.input.request.Messages = []llm.Message{
		llm.CreateSystemMessage(taskLanguageInstruction("en")),
		sumUserText("Continue the saved review."),
		llm.CreateSystemMessage(taskLanguageInstruction("zh-CN")),
	}
	captured := sumClone(f.input.request)
	f.mustRun(t)
	sent := f.recorded[0]
	if !reflect.DeepEqual(sent.Messages[:len(sent.Messages)-1], captured.Messages) || !reflect.DeepEqual(f.input.request, captured) {
		t.Fatal("captured prefix changed")
	}
}

func TestSummaryKeepsRollupSystemRulesStableWhenGuidanceChanges(t *testing.T) {
	f := sumSetup(t)
	f.input.children = []IntervalReport{f.input.draft}
	f.input.draft.Level, f.input.draft.Children = 1, []string{f.input.draft.ID}
	f.input.settings.SummaryPrompt = "First global guidance."
	f.input.settings.LevelPrompts = []string{"", "First level guidance."}
	f.mustRun(t)
	f.input.settings.SummaryPrompt = "Updated global guidance."
	f.input.settings.LevelPrompts = []string{"", "Updated level guidance."}
	f.mustRun(t)
	first, second := f.recorded[0], f.recorded[1]
	if *first.System != *second.System || strings.Contains(*first.System, "global guidance") {
		t.Fatal("rollup system changed with guidance")
	}
	messages := sumJSON(second.Messages)
	for _, part := range []string{"Updated global guidance.", "Updated level guidance.", f.input.children[0].Summary.Progress[0]} {
		if !strings.Contains(messages, part) {
			t.Fatalf("missing %q", part)
		}
	}
}

func TestSummaryGivesRollupsChildEvidenceWithoutToolCounters(t *testing.T) {
	f := sumSetup(t)
	child := f.input.draft
	child.ToolCount = 123
	f.input.children = []IntervalReport{child}
	f.input.draft.Level, f.input.draft.Children = 1, []string{child.ID}
	f.mustRun(t)
	text := sumLastText(t, f.recorded[0])
	marker := "Combine these completed child reports:\n"
	var got []map[string]any
	if err := json.Unmarshal([]byte(text[strings.Index(text, marker)+len(marker):]), &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"start": isoString(child.Start), "end": isoString(child.End), "summary": map[string]any{
		"progress": []any{sumSummary.Progress[0]}, "uncertainties": []any{}, "userActions": []any{},
	}}}
	if !reflect.DeepEqual(got, want) || child.ToolCount != 123 {
		t.Fatalf("children = %v", got)
	}
}

func TestSummaryRecordsTheRequestBeforeDispatch(t *testing.T) {
	f := sumSetup(t)
	if got := f.mustRun(t); !reflect.DeepEqual(got, sumSummary) {
		t.Fatalf("summary = %+v", got)
	}
	if !reflect.DeepEqual(f.adapter.events, []string{"record", "stream"}) || !f.adapter.closed {
		t.Fatalf("events = %v closed = %v", f.adapter.events, f.adapter.closed)
	}
}

func TestSummaryUsesIndependentControlsWithoutConversationStopStrings(t *testing.T) {
	f := sumSetup(t)
	f.input.request.Temperature = ptr(0.7)
	f.input.request.Stop = []string{"Result"}
	if got := f.mustRun(t); !reflect.DeepEqual(got, sumSummary) {
		t.Fatalf("summary = %+v", got)
	}
	sent := f.recorded[0]
	if sent.MaxTokens == nil || *sent.MaxTokens != 4096 || sent.Temperature != nil || sent.Stop != nil {
		t.Fatalf("controls = %v %v %v", sent.MaxTokens, sent.Temperature, sent.Stop)
	}
	if *f.input.request.Temperature != 0.7 || !reflect.DeepEqual(f.input.request.Stop, []string{"Result"}) {
		t.Fatal("input controls mutated")
	}
}

func TestSummaryKeepsSessionRoutingForRollupsAndFormatRepair(t *testing.T) {
	f := sumSetup(t)
	f.input.request.SessionID = "summary-session"
	f.input.request.Messages = []llm.Message{sumUserText("Private main context.")}
	f.input.children = []IntervalReport{f.input.draft}
	f.input.draft.Level, f.input.draft.Children = 1, []string{f.input.draft.ID}
	f.recordHooks = []func() error{
		func() error { f.adapter.chunks = textChunksOf("Invalid JSON"); return nil },
		func() error { f.adapter.chunks = sumChunks(); return nil },
	}
	if got := f.mustRun(t); !reflect.DeepEqual(got, sumSummary) {
		t.Fatalf("summary = %+v", got)
	}
	if len(f.recorded) != 2 {
		t.Fatalf("records = %d", len(f.recorded))
	}
	for _, request := range f.recorded {
		if request.SessionID != "summary-session" || strings.Contains(sumJSON(request.Messages), "Private main context.") {
			t.Fatalf("request = %+v", request)
		}
	}
}

func TestSummaryDoesNotDispatchWhenRecordingFails(t *testing.T) {
	f := sumSetup(t)
	f.recordHooks = []func() error{func() error { return errors.New("Storage unavailable") }}
	if _, err := f.run(); err == nil || !strings.Contains(err.Error(), "Storage unavailable") {
		t.Fatalf("err = %v", err)
	}
	if len(f.adapter.events) != 0 {
		t.Fatalf("events = %v", f.adapter.events)
	}
}

func TestSummaryRejectsInvalidStreamsAndClosesThemWithoutARepair(t *testing.T) {
	stopChunks := sumChunks()
	for _, tc := range []struct {
		name     string
		response []llm.StreamChunk
		message  string
	}{
		{"tool start", []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockToolCall)}, "cannot call tools"},
		{"completed tool block", []llm.StreamChunk{llm.BlockEndChunk(0, llm.ToolCallBlock("finished-tool", "echo", "{}"))}, "cannot call tools"},
		{"tool delta", []llm.StreamChunk{llm.ToolCallDeltaChunk(0, "fixture-tool", nil, "{}")}, "cannot call tools"},
		{"missing finish", stopChunks[:1], "did not finish normally"},
		{"token limit", []llm.StreamChunk{stopChunks[0], llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil)}, "did not finish normally"},
		{"data after finish", append(append([]llm.StreamChunk{}, stopChunks...), llm.TextDeltaChunk(0, "Unexpected content")), "after its terminal finish"},
		{"provider failure", []llm.StreamChunk{llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{Code: "AUTH", Message: "Invalid API key"}}, nil)}, "AUTH: Invalid API key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := sumSetup(t)
			f.adapter.chunks = tc.response
			if _, err := f.run(); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("err = %v", err)
			}
			if len(f.recorded) != 1 || !f.adapter.closed {
				t.Fatalf("records = %d closed = %v", len(f.recorded), f.adapter.closed)
			}
		})
	}
}

func TestSummaryCountsUTF8BytesAndClosesOversizedStreams(t *testing.T) {
	f := sumSetup(t)
	f.adapter.chunks = []llm.StreamChunk{llm.BlockEndChunk(0, llm.TextBlock(strings.Repeat("任务", 100)))}
	f.input.settings.MaxResponseBytes = 300
	if _, err := f.run(); err == nil || !strings.Contains(err.Error(), "maxResponseBytes") {
		t.Fatalf("err = %v", err)
	}
	if !f.adapter.closed {
		t.Fatal("stream not closed")
	}
}

func TestSummaryDoesNotDispatchAfterCancellationDuringRecording(t *testing.T) {
	f := sumSetup(t)
	started, release := make(chan struct{}), make(chan struct{})
	f.input.record = func(StoredRequest) error {
		close(started)
		<-release
		return nil
	}
	signal, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := summarizeReport(f.runtime, f.input, signal)
		done <- err
	}()
	<-started
	cancel(errors.New("Canceled while recording"))
	close(release)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "Canceled while recording") {
		t.Fatalf("err = %v", err)
	}
	if len(f.adapter.events) != 0 {
		t.Fatalf("events = %v", f.adapter.events)
	}
}
