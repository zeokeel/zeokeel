// Port of DSH packages/compaction/compaction-basic/tests/manual-compaction.spec.ts
// — the `compactNow through the real loop` suite plus the transaction and
// classification cases a real Agent can express.
//
// Only the model is scripted: the plugin, the loop, the agent, the session
// store, the durability checkpoint and the projections are real.

package compactionbasic

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// manualAgent is DSH `command-compact`'s view of a live agent: its session, its
// live route options and its idle maintenance gate.
func manualAgent(agent coreagent.Agent) compaction.ManualCompactAgentContext {
	options := compaction.CompactionAgentOptions{}
	if live := agent.Options(); live != nil {
		options.Provider, options.Model = live.Provider, live.Model
	}
	return compaction.ManualCompactAgentContext{
		CompactionAgentContext: compaction.CompactionAgentContext{Session: agent.Session(), Options: options},
		RunMaintenance:         agent.RunMaintenance,
	}
}

// seedManualHistory drives one real turn so the closed history holds a
// compactable older span.
func seedManualHistory(t *testing.T, bench *basicBench, agent coreagent.Agent) {
	t.Helper()
	bench.turn(t, agent, strings.Repeat("older conversation history ", 60))
	bench.root.LoggerService().ClearBuffer()
}

// compactNowFailure asserts one classified manual-compaction rejection.
func compactNowFailure(t *testing.T, err error) *compaction.ManualCompactionError {
	t.Helper()
	manual, ok := compaction.AsManualCompactionError(err)
	if !ok {
		t.Fatalf("expected a ManualCompactionError, got %v", err)
	}
	return manual
}

// TestCompactNowCommitsAStandaloneBracketAndCheckpointsDurability is DSH's
// `commits a standalone bracket without consuming a turn number and
// checkpoints durability`.
func TestCompactNowCommitsAStandaloneBracketAndCheckpointsDurability(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
		},
	})
	agent := bench.create(t, "manual-compact")
	seedManualHistory(t, bench, agent)
	flushes := 0
	if _, err := session.OnFlush(bench.root, func(context.Context, *session.Session) error {
		flushes++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	turnsBefore := countType(eventTypes(agent.Session().Events()), session.EventTurnStart)

	commandID := commands.CommandId("manual-compact-command")
	result, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), commandID)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		t.Fatal("no manual compaction result")
	}
	if result.SourceCommandID != commandID {
		t.Fatalf("source command = %q", result.SourceCommandID)
	}
	if flushes != 1 {
		t.Fatalf("flushes = %d", flushes)
	}
	if got := countType(eventTypes(agent.Session().Events()), session.EventTurnStart); got != turnsBefore {
		t.Fatalf("manual compaction opened a turn: %d -> %d", turnsBefore, got)
	}
	var start, summary, end *session.SessionEvent
	events := agent.Session().Events()
	for index := range events {
		switch events[index].Type {
		case compaction.EventStart:
			start = &events[index]
		case compaction.EventSummary:
			summary = &events[index]
		case compaction.EventEnd:
			end = &events[index]
		}
	}
	if start == nil || summary == nil || end == nil {
		t.Fatalf("incomplete bracket: %v", eventTypes(events))
	}
	startData, err := session.DecodeData[compaction.StartData](*start)
	if err != nil {
		t.Fatal(err)
	}
	if startData.Turn != nil || startData.CompactionID != result.CompactionID || startData.SourceCommandID != commandID {
		t.Fatalf("start bracket = %+v", startData)
	}
	endData, err := session.DecodeData[compaction.EndData](*end)
	if err != nil {
		t.Fatal(err)
	}
	if endData.Turn != nil || endData.CompactionID != result.CompactionID || endData.SourceCommandID != commandID {
		t.Fatalf("end bracket = %+v", endData)
	}
	summaryData, err := session.DecodeData[compaction.SummaryData](*summary)
	if err != nil {
		t.Fatal(err)
	}
	if summaryData.SourceCommandID != commandID {
		t.Fatalf("summary source command = %q", summaryData.SourceCommandID)
	}
	// The replacement carries the same correlation.
	replacement := events[summary.Seq+1]
	if replacement.Type != session.EventUserMessage {
		t.Fatalf("replacement type = %s", replacement.Type)
	}
	message, err := agent.Session().DeriveEventMessage(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if !compaction.IsCompactCheckpointSource(message.Source) {
		t.Fatal("the replacement is not a compact checkpoint")
	}
	source, ok := compaction.DecodeCompactCheckpointSource(message.Source)
	if !ok || source.CompactionID != result.CompactionID || source.SourceCommandID != commandID {
		t.Fatalf("checkpoint correlation = %+v", source)
	}
}

// TestCompactNowWithholdsAPromptAcceptedDuringSummarization is DSH's `holds a
// prompt accepted during summarization until the standalone bracket is
// flushed`.
func TestCompactNowWithholdsAPromptAcceptedDuringSummarization(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("after compaction")),
		},
	})
	agent := bench.create(t, "manual-withhold")
	seedManualHistory(t, bench, agent)

	gate := make(chan struct{})
	entered := make(chan struct{})
	var enterOnce sync.Once
	bench.adapter.BeforePrepare = func() {
		enterOnce.Do(func() { close(entered) })
		<-gate
	}
	flushed := make(chan int, 1)
	if _, err := session.OnFlush(bench.root, func(context.Context, *session.Session) error {
		flushed <- len(agent.Session().Events())
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
		done <- err
	}()
	<-entered
	if got := agent.Status(); got != coreagent.StatusIdle {
		t.Fatalf("agent status during maintenance = %s", got)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("after compaction")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	// The waking prompt waits for the bracket to settle.
	time.Sleep(5 * time.Millisecond)
	if got := len(bench.adapter.Requests()); got != 1 {
		t.Fatalf("requests while summarizing = %d", got)
	}
	if got := countType(eventTypes(agent.Session().Events()), session.EventTurnStart); got != 1 {
		t.Fatalf("a turn opened during maintenance: %d (%v)", got, eventTypes(agent.Session().Events()))
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitBenchIdle(t, agent)

	events := agent.Session().Events()
	index := func(eventType string) int {
		for at, event := range events {
			if event.Type == eventType {
				return at
			}
		}
		return -1
	}
	start, summary, end := index(compaction.EventStart), index(compaction.EventSummary), index(compaction.EventEnd)
	flushAt := <-flushed
	nextTurn := -1
	for at := len(events) - 1; at >= 0; at-- {
		if events[at].Type == session.EventTurnStart {
			nextTurn = at
			break
		}
	}
	if start < 0 || summary < 0 || end < 0 || nextTurn < 0 {
		t.Fatalf("missing markers: %v", eventTypes(events))
	}
	// flushAt is the event count observed at the durability checkpoint, i.e. the
	// index the next appended event lands on.
	if !(start < summary && summary < end && end < flushAt && flushAt <= nextTurn) {
		t.Fatalf("order start=%d summary=%d end=%d flush=%d turn=%d", start, summary, end, flushAt, nextTurn)
	}
	requests := bench.adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	text := summarizedText(requests[2])
	if !strings.Contains(text, "checkpoint") {
		t.Fatalf("the withheld prompt did not see the checkpoint: %q", text)
	}
	if strings.Contains(text, strings.Repeat("older conversation history ", 60)) {
		t.Fatal("the shadowed history still reaches the model")
	}
	if !strings.Contains(text, "after compaction") {
		t.Fatal("the withheld prompt was lost")
	}
}

// TestCompactNowReportsBusyWithoutSummarizing is DSH's `reports busy without
// summarizing when a prompt already owns the next turn` plus the live-bracket
// and open-turn admission cases.
func TestCompactNowReportsBusyWithoutSummarizing(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("queued answer")),
		},
	})
	agent := bench.create(t, "manual-busy")
	seedManualHistory(t, bench, agent)

	// A prompt already owns the next turn.
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("first in line")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	_, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	if manual := compactNowFailure(t, err); manual.Code != compaction.ErrBusy {
		t.Fatalf("code = %q", manual.Code)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("busy manual compaction summarized %d times", got)
	}
	waitBenchIdle(t, agent)
	if got := countType(eventTypes(agent.Session().Events()), compaction.EventStart); got != 0 {
		t.Fatalf("a busy request opened a bracket: %d", got)
	}

	// A durable unmatched bracket blocks the next attempt.
	appendSessionEvent(t, agent.Session(), compaction.EventStart, compaction.StartData{CompactionID: "live", Turn: nil}, nil)
	_, err = bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	manual := compactNowFailure(t, err)
	if manual.Code != compaction.ErrBusy || !strings.Contains(manual.Error(), "compaction lock is already active") {
		t.Fatalf("live bracket = %+v", manual)
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("blocked manual compaction summarized %d times", got)
	}
}

// TestCompactNowClassifiesASummaryFailureAndReleasesAdmission is DSH's
// `releases turn admission after a summarizer failure and records the failed
// attempt`.
func TestCompactNowClassifiesASummaryFailureAndReleasesAdmission(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
			agentlooptestkit.ThrowEntry(errors.New("summarizer unavailable")),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("runs after the failure")),
		},
	})
	agent := bench.create(t, "manual-failure")
	seedManualHistory(t, bench, agent)
	before := agent.Session().Surface().Nodes()

	_, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	manual := compactNowFailure(t, err)
	if manual.Code != compaction.ErrSummary {
		t.Fatalf("code = %q (%v)", manual.Code, manual.Cause)
	}
	if got := agent.Session().Surface().Nodes(); len(got) != len(before) {
		t.Fatalf("surface changed on failure: %v -> %v", before, got)
	}
	events := agent.Session().Events()
	markers := []string{}
	for _, event := range events {
		if strings.HasPrefix(event.Type, "compaction/") {
			markers = append(markers, event.Type)
		}
	}
	if len(markers) != 2 || markers[0] != compaction.EventStart || markers[1] != compaction.EventEnd {
		t.Fatalf("failure markers = %v", markers)
	}
	last := events[len(events)-1]
	endData, err := session.DecodeData[compaction.EndData](last)
	if err != nil {
		t.Fatal(err)
	}
	if endData.Error == nil || !strings.Contains(*endData.Error, "summarizer unavailable") {
		t.Fatalf("end brace error = %v", endData.Error)
	}
	// Admission is released: the next turn runs normally.
	bench.turn(t, agent, "runs after the failure")
	if got := len(bench.adapter.Requests()); got != 3 {
		t.Fatalf("requests = %d", got)
	}
}

// TestCompactNowReturnsNilWithoutABracket is DSH's `returns null without
// writing a bracket for history that cannot be compacted`.
func TestCompactNowReturnsNilWithoutABracket(t *testing.T) {
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
	})
	agent := bench.create(t, "manual-empty")

	result, err := bench.engine.CompactNow(manualAgent(agent), context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		t.Fatalf("result = %+v", result)
	}
	if got := compactionEvents(agent.Session()); len(got) != 0 {
		t.Fatalf("bracket for un-compactable history: %v", eventTypes(agent.Session().Events()))
	}
	if got := wroteSummary(bench); got != 0 {
		t.Fatalf("summarization requests = %d", got)
	}
}

// TestCompactNowPreservesTheCallerCancellationReason is DSH's `preserves the
// exact cancellation reason when the summarizer also rejects` and `aborts
// before committing when cancellation lands after summarization`.
func TestCompactNowPreservesTheCallerCancellationReason(t *testing.T) {
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	reason := errors.New("cancelled by the caller")
	bench := bootBench(t, benchConfig{
		plugin:  map[string]any{"headroomTokens": 0, "maxTokens": 8192},
		windows: map[string]int{"mock": 100000},
		entries: []agentlooptestkit.ScriptEntry{
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
			agentlooptestkit.ComputeEntry(func(*llm.GenerateOptions) []llm.StreamChunk {
				cancel(reason)
				return agentlooptestkit.TextResponse("aborted summary")
			}),
		},
	})
	agent := bench.create(t, "manual-cancel")
	seedManualHistory(t, bench, agent)

	_, err := bench.engine.CompactNow(manualAgent(agent), signal, "")
	if !errors.Is(err, reason) {
		t.Fatalf("cancellation reason lost: %v", err)
	}
	events := agent.Session().Events()
	if got := countType(eventTypes(events), compaction.EventSummary); got != 0 {
		t.Fatalf("a cancelled attempt committed a summary: %d (%v)", got, eventTypes(events))
	}
	markers := []string{}
	for _, event := range events {
		if strings.HasPrefix(event.Type, "compaction/") {
			markers = append(markers, event.Type)
		}
	}
	if len(markers) != 2 || markers[0] != compaction.EventStart || markers[1] != compaction.EventEnd {
		t.Fatalf("cancel markers = %v", markers)
	}
}
