// Port of the `compaction region transaction` and range-selection cases of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts and
// tests/manual-compaction.spec.ts.

package compactionbasic

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const testModel = "test-model"

// regionContext mounts the projection registry and the token meter.
func regionContext(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sp.Plugin{}, tokenmeter.Plugin{}} {
		fiber, err := ctx.Plugin(plugin, nil)
		if err != nil {
			t.Fatal(err)
		}
		if fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
		}
	}
	return ctx
}

func meterOf(t *testing.T, ctx cordis.Context) *tokenmeter.TokenMeter {
	t.Helper()
	meter, ok := ctx.Get(tokenmeter.Key)
	if !ok {
		t.Fatal("tokenMeter missing")
	}
	return meter
}

// conversation builds closed turns followed by one open turn.
func conversation(t *testing.T, turns int, text string, system string) *session.Session {
	t.Helper()
	s, err := session.NewSession("conversation", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for turn := 1; turn <= turns; turn++ {
		appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
		if turn == 1 && system != "" {
			appendEvent(t, s, session.EventSystemMessage, session.SystemMessageData{
				Turn: turn, Step: 1, Message: llm.CreateSystemMessage(system),
			}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		}
		appendEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text + " user " + itoa(turn))}, llm.MessageSource{Kind: "user"}),
			&session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendEvent(t, s, session.EventStepStart, session.StepData{Turn: turn, Step: 1}, nil)
		if turn == 1 {
			appendEvent(t, s, session.EventRequestHeader, session.RequestHeaderData{
				Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: testModel, Model: testModel}},
				Reason: session.HeaderInitial,
			}, nil)
		}
		appendEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
			Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text + " assistant " + itoa(turn))},
				llm.AssistantProviderMetadata{Provider: testModel, Model: testModel}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		appendEvent(t, s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1}, nil)
		appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	}
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turns + 1}, nil)
	return s
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

// stubSummarizer records calls and returns one fixed summary.
type stubSummarizer struct {
	summary []llm.ContentBlock
	err     error
	mutate  func()
	calls   int
	last    SummarizationInput
}

func (s *stubSummarizer) summarize(input SummarizationInput, session *session.Session, signal context.Context) (SummaryResult, error) {
	s.calls++
	s.last = input
	if s.mutate != nil {
		s.mutate()
	}
	if s.err != nil {
		return SummaryResult{}, s.err
	}
	usage := llm.TokenUsage{InputTokens: 7, OutputTokens: 3}
	return SummaryResult{Summary: s.summary, Provider: "summary-provider", Model: "summary-model",
		MaxTokens: ptr(123), Usage: &usage, RawOutput: s.summary, LlmStreamCall: true}, nil
}

// dependencies builds the region dependencies around one stub summarizer.
func dependencies(t *testing.T, ctx cordis.Context, summarizer *stubSummarizer) RegionDependencies {
	deps := RegionDependencies{
		Meter:     meterOf(t, ctx),
		Summarize: summarizer.summarize,
		Recover: func(err error, s *session.Session, sourceEventSeqs []session.SessionSeq, signal context.Context) (bool, error) {
			return false, nil
		},
	}
	return deps
}

func TestSelectsTheFirstNonSystemNodeAndKeepsAPricedTail(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 4, strings.Repeat("fixture ", 40), "SYSTEM HEAD")
	meter := meterOf(t, ctx)
	measurement, err := meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	start, end, ok, err := SelectCompactableRange(s, measurement, 0)
	if err != nil || !ok {
		t.Fatalf("select: %v ok=%v", err, ok)
	}
	nodes := s.Surface().Nodes()
	eq(t, start, nodes[1])
	// A zero retain budget keeps the newest node, so the cutoff is the one
	// before it.
	eq(t, end, nodes[len(nodes)-2])

	// A retain budget that swallows everything but the system head declines.
	if _, _, ok, _ := SelectCompactableRange(s, measurement, 1<<20); ok {
		t.Fatal("retention left a compactable range")
	}
}

func TestRejectsAMeterSnapshotThatIsNotTheCurrentSurface(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 1, "text", "")
	meter := meterOf(t, ctx)
	measurement, err := meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	measurement.Nodes = measurement.Nodes[:1]
	if _, _, _, err := SelectCompactableRange(s, measurement, 0); err == nil ||
		!strings.Contains(err.Error(), "does not match the current session surface") {
		t.Fatalf("mismatch: %v", err)
	}
}

func TestLandsAFramedReplayableCheckpoint(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 4, strings.Repeat("fixture ", 40), "")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("small checkpoint")}}
	deps := dependencies(t, ctx, summarizer)
	nodes := s.Surface().Nodes()
	start, end := nodes[1], nodes[len(nodes)-1]

	result, err := CompactSurfaceRegion(deps, s, start, end, CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, summarizer.calls, 1)
	eq(t, result.ShadowedRange, compaction.ShadowedRange{Start: start, End: end})
	if result.ShadowedTokenCount <= 0 {
		t.Fatal("no shadowed token price")
	}

	events := s.Events()
	eq(t, events[result.StartSeq].Type, compaction.EventStart)
	eq(t, events[result.SummarySeq].Type, compaction.EventSummary)
	eq(t, events[result.EndSeq].Type, compaction.EventEnd)
	final := events[len(events)-2]
	eq(t, final.Type, session.EventUserMessage)
	eq(t, final.SurfaceOp, &session.SurfaceOp{Replace: true, StartSeq: start, EndSeq: end})
	eq(t, final.SourceEventSeqs, append([]session.SessionSeq{result.StartSeq, result.SummarySeq}, result.ShadowedSeqs...))

	summaryData, err := session.DecodeData[compaction.SummaryData](events[result.SummarySeq])
	if err != nil {
		t.Fatal(err)
	}
	eq(t, summaryData.Provider, "summary-provider")
	eq(t, summaryData.Model, "summary-model")
	eq(t, *summaryData.MaxTokens, 123)
	eq(t, len(summaryData.ShadowedSeqs), len(result.ShadowedSeqs))
	eq(t, summaryData.LlmStreamCall, true)

	// The replacement is the framed checkpoint.
	message, err := s.DeriveEventMessage(final)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(message.Content), 3)
	if !strings.HasPrefix(message.Content[0].Text, CheckpointPreamble) ||
		!strings.HasSuffix(message.Content[0].Text, summaryOpenTag) {
		t.Fatalf("frame preamble wrong: %q", message.Content[0].Text)
	}
	eq(t, message.Content[1].Text, "small checkpoint")
	eq(t, message.Content[2].Text, summaryCloseTag)
	if !compaction.IsCompactCheckpointSource(message.Source) {
		t.Fatal("checkpoint source missing")
	}
	// Replay produces the same replacement.
	replay, err := session.NewSession("conversation", s.Events(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := s.DeriveMessages()
	got, _ := replay.DeriveMessages()
	eq(t, len(got), len(want))
	for index := range got {
		eq(t, string(mustJSON(t, got[index])), string(mustJSON(t, want[index])))
	}
}

func TestReplaysTheSystemHeadAndRoutedTools(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, strings.Repeat("fixture ", 40), "SYSTEM HEAD")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("checkpoint")}}
	nodes := s.Surface().Nodes()
	if _, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(summarizer.last.Messages) == 0 {
		t.Fatal("no replayed messages")
	}
	first := summarizer.last.Messages[0]
	eq(t, first.Role, llm.RoleSystem)
	eq(t, first.Content[0].Text, "SYSTEM HEAD")
}

func TestRejectsARangeCoveringTheInitialSystemNode(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, "text", "SYSTEM HEAD")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[0], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	if err == nil || !strings.Contains(err.Error(), "protected initial system message") {
		t.Fatalf("system head protection: %v", err)
	}
	eq(t, summarizer.calls, 0)
}

func TestRejectsReversedAndUnbalancedBoundaries(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, "text", "")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}
	deps := dependencies(t, ctx, summarizer)
	nodes := s.Surface().Nodes()
	if _, err := CompactSurfaceRegion(deps, s, nodes[3], nodes[1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background()); err == nil ||
		!strings.Contains(err.Error(), "is after end seq") {
		t.Fatalf("reversed: %v", err)
	}
	// A tool pair may not be split: a range that starts at the result and ends
	// at the call is not a balanced span.
	toolSession := toolConversation(t)
	toolNodes := toolSession.Surface().Nodes()
	if _, err := CompactSurfaceRegion(dependencies(t, ctx, &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}),
		toolSession, toolNodes[2], toolNodes[1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background()); err == nil ||
		!strings.Contains(err.Error(), "is after end seq") {
		t.Fatalf("reversed tool span: %v", err)
	}
	if _, err := CompactSurfaceRegion(dependencies(t, ctx, &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}),
		toolSession, toolNodes[1], toolNodes[1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background()); err == nil ||
		!strings.Contains(err.Error(), "balanced boundary") {
		t.Fatalf("unbalanced tool span: %v", err)
	}
}

func TestRequiresAnOpenTurn(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, "text", "")
	// Close the open turn the fixture leaves.
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 3, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	if err == nil || !strings.Contains(err.Error(), "no open turn") {
		t.Fatalf("open turn: %v", err)
	}
}

func TestRejectsAnActiveCompactionBracket(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, "text", "")
	appendEvent(t, s, compaction.EventStart, compaction.StartData{CompactionID: "busy", Turn: ptr(3)}, nil)
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	var manual *compaction.ManualCompactionError
	if !errors.As(err, &manual) || manual.Code != compaction.ErrBusy {
		t.Fatalf("busy: %v", err)
	}
	if err := AssertNoActiveCompaction(s, "automatic pressure compaction"); err == nil {
		t.Fatal("active bracket not detected")
	}
}

func TestRecordsSummarizerFailureWithoutMutatingTheSurface(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, "text", "")
	before := s.Surface().Nodes()
	summarizer := &stubSummarizer{err: errors.New("provider exploded")}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	if err == nil || !strings.Contains(err.Error(), "provider exploded") {
		t.Fatalf("failure: %v", err)
	}
	eq(t, s.Surface().Nodes(), before)
	events := s.Events()
	final := events[len(events)-1]
	eq(t, final.Type, compaction.EventEnd)
	endData, err := session.DecodeData[compaction.EndData](events[len(events)-1])
	if err != nil {
		t.Fatal(err)
	}
	if endData.Error == nil || !strings.Contains(*endData.Error, "provider exploded") {
		t.Fatalf("end bracket error: %#v", endData.Error)
	}
}

func TestRejectsANonShrinkingSummary(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 1, "text", "")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock(strings.Repeat("big ", 5000))}}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[0], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	if err == nil || !strings.Contains(err.Error(), "summary is not smaller than the shadowed content") {
		t.Fatalf("shrink check: %v", err)
	}
}

func TestRejectsAConcurrentSurfaceAppendBeforeCommitting(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 2, strings.Repeat("fixture ", 40), "")
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("checkpoint")}}
	summarizer.mutate = func() {
		appendEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("concurrent")}, llm.MessageSource{Kind: "user"}),
			&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, context.Background())
	var changed *SurfaceChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("surface change: %v", err)
	}
}

func TestManualFailuresAreClassified(t *testing.T) {
	ctx := regionContext(t)
	// changed: the selected span is rewritten while summarizing.
	s := conversation(t, 2, strings.Repeat("fixture ", 40), "")
	closeOpenTurn(t, s, 3)
	summarizer := &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("checkpoint")}}
	summarizer.mutate = func() {
		// Rewrite the selected span's first node while summarizing.
		target := s.Surface().Nodes()[1]
		appendEvent(t, s, session.EventUserMessage,
			llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("rewritten")}, llm.MessageSource{Kind: "user"}),
			&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(target, target), SourceEventSeqs: []session.SessionSeq{target}})
	}
	nodes := s.Surface().Nodes()
	_, err := CompactSurfaceRegion(dependencies(t, ctx, summarizer), s, nodes[1], nodes[len(nodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: false, WholeSurface: false}, context.Background())
	var manual *compaction.ManualCompactionError
	if !errors.As(err, &manual) || manual.Code != compaction.ErrChanged {
		t.Fatalf("changed classification: %v", err)
	}

	// summary: the summarizer failed.
	failed := conversation(t, 2, strings.Repeat("fixture ", 40), "")
	closeOpenTurn(t, failed, 3)
	failedNodes := failed.Surface().Nodes()
	_, err = CompactSurfaceRegion(dependencies(t, ctx, &stubSummarizer{err: errors.New("nope")}), failed,
		failedNodes[1], failedNodes[len(failedNodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: false, WholeSurface: false}, context.Background())
	if !errors.As(err, &manual) || manual.Code != compaction.ErrSummary {
		t.Fatalf("summary classification: %v", err)
	}

	// busy: an open turn blocks a standalone manual bracket.
	open := conversation(t, 2, strings.Repeat("fixture ", 40), "")
	openNodes := open.Surface().Nodes()
	_, err = CompactSurfaceRegion(dependencies(t, ctx, &stubSummarizer{summary: []llm.ContentBlock{llm.TextBlock("x")}}), open,
		openNodes[1], openNodes[len(openNodes)-1],
		CompactionTransactionOptions{OwnerCurrentTurn: false, WholeSurface: false}, context.Background())
	if !errors.As(err, &manual) || manual.Code != compaction.ErrBusy {
		t.Fatalf("busy classification: %v", err)
	}
}

func TestAnsweredRouteProjectionFoldsSourcesAndKeepsIdentity(t *testing.T) {
	s := conversation(t, 2, "text", "")
	state := AnsweredRouteProjectionDefinition.Init(s.Header(), 0)
	for _, event := range s.Events() {
		state = AnsweredRouteProjectionDefinition.Apply(state, event)
	}
	if state == nil || state.Provider != testModel || state.Model != testModel {
		t.Fatalf("state: %#v", state)
	}
	// An unrelated event keeps the reference.
	before := state
	state = AnsweredRouteProjectionDefinition.Apply(state, s.Events()[0])
	if state != before {
		t.Fatal("unrelated event replaced the state")
	}
	// A restated route also keeps the reference.
	events := s.Events()
	for _, event := range events {
		if event.Type == session.EventAssistantMessage {
			state = AnsweredRouteProjectionDefinition.Apply(state, event)
			break
		}
	}
	if state != before {
		t.Fatal("unchanged route replaced the state")
	}
}

// closeOpenTurn ends the fixture's trailing open turn.
func closeOpenTurn(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
}

func itoa(value int) string { return fmtInt(value) }

func fmtInt(value int) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := jsonMarshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// toolConversation builds three closed tool turns followed by one open turn.
func toolConversation(t *testing.T) *session.Session {
	t.Helper()
	s, err := session.NewSession("tools", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	callID := llm.ToolCallID("call-1")
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	appendEvent(t, s, session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(strings.Repeat("request ", 300))}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	appendEvent(t, s, session.EventRequestHeader, session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: testModel, Model: testModel}},
		Reason: session.HeaderInitial,
	}, nil)
	appendEvent(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{
			llm.TextBlock(strings.Repeat("calling ", 300)), llm.ToolCallBlock(callID, "read", "{}"),
		}, llm.AssistantProviderMetadata{Provider: testModel, Model: testModel}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(t, s, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: callID, Name: "read", Arguments: "{}"}, nil)
	appendEvent(t, s, session.EventToolResult, session.ToolResultData{
		Turn: 1, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("result ", 300))},
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	return s
}
