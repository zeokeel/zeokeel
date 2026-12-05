// Port of tests/session-history-journal.host.spec.ts (21 cases): the raw
// Session journal transport (durable frames plus optional Assistant-stream
// frames) and message-aligned pagination.
//
// The opening-observation races drive `HistoryController.observeSession`, the
// Go seam for DSH's `vi.spyOn(ctx.sessionQuery, 'observeSession')` (nil =
// the composed service). Two DSH assertions spy on `session.snapshotEvents`
// and `Math.min`; the Go journal pushes committed events structurally and
// computes two-argument minima, so those cases assert the observable journal
// instead (PARITY 偏差).

package sessioncontroller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// startWebFollow drives one WebController.Follow call on its own goroutine.
func startWebFollow(web *WebController, request SessionFollowRequest) *specFollow {
	signal, cancel := context.WithCancel(context.Background())
	follow := &specFollow{frames: make(chan any, 64), done: make(chan error, 1), cancel: cancel}
	go func() {
		follow.done <- web.Follow(request, signal, func(frame any) error {
			select {
			case follow.frames <- frame:
			case <-signal.Done():
			}
			return nil
		})
	}()
	return follow
}

// journalSession appends one assistant text message.
func journalAssistantMessage(t *testing.T, s *session.Session, text string, step int, turn int) session.SessionEvent {
	t.Helper()
	message := llm.CreateAssistantMessage(
		[]llm.ContentBlock{llm.TextBlock(text)},
		llm.AssistantProviderMetadata{Provider: "p", Model: "m"},
	)
	event, err := s.Append("assistant/message", map[string]any{
		"turn": turn, "step": step, "message": message,
		"stream": []any{map[string]any{
			"type": "text-chunks", "time0": 1, "index": 0, "dt": []any{}, "texts": []any{text},
		}},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

// journalUserMessage appends one human prompt.
func journalUserMessage(t *testing.T, s *session.Session, text string) session.SessionEvent {
	t.Helper()
	event, err := s.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

// journalLiveAgent builds the idle Agent stub a follow observes.
func journalLiveAgent(h *testHost, s *session.Session) *specAgent {
	return &specAgent{id: s.ID(), session: s, ctx: h.root, status: agent.StatusRunning, inbox: newSpecInbox()}
}

// emitAssistant publishes one assistant frame for one Agent.
func emitAssistant(h *testHost, live agent.Agent, frame agent.AssistantStreamFrame) {
	h.root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{Agent: live, Frame: frame})
}

// journalEventEntry asserts one follow frame is a durable event.
func journalEventEntry(t *testing.T, frame any) SessionEventEntry {
	t.Helper()
	entry, ok := frame.(SessionEventEntry)
	if !ok {
		t.Fatalf("frame = %#v, want an event entry", frame)
	}
	return entry
}

// journalAssistantFrame asserts one follow frame is an assistant frame.
func journalAssistantFrame(t *testing.T, frame any) SessionAssistantStreamFrameWire {
	t.Helper()
	wire, ok := frame.(SessionAssistantStreamFrameWire)
	if !ok {
		t.Fatalf("frame = %#v, want an assistant frame", frame)
	}
	return wire
}

// TestJournalOpensAnEmptyOptedInBaseline ports "opens an empty opted-in
// Assistant baseline before any live attempt exists".
func TestJournalOpensAnEmptyOptedInBaseline(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-empty", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 0 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
}

// TestJournalFiltersForeignAndCoveredFrames ports "filters foreign and
// opening-baseline frames buffered during the source observation".
func TestJournalFiltersForeignAndCoveredFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-filter", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	entered := make(chan struct{})
	release := make(chan struct{})
	original := h.controller.history.observeSession
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		close(entered)
		<-release
		if original != nil {
			return original(sessionID, options)
		}
		query, ok := h.root.Get(sessionquery.Key)
		if !ok || query == nil {
			t.Fatal("sessionQuery is unavailable")
		}
		return query.ObserveSession(sessionID, options)
	}
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	<-entered
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "buffered-opening-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "buffered-opening-attempt", Revision: 2, Index: 0, Time: 2,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "buffered"},
	})
	foreign := h.createSession(t, "journal-foreign", &session.SessionHeaderMeta{Cwd: "/workspace"})
	emitAssistant(h, journalLiveAgent(h, foreign), agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "foreign-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	close(release)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 2 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "turn/start" {
		t.Fatalf("increment = %#v", entry)
	}
}

// TestJournalKeepsLiveFIFOOrder ports "opens an opted-in assistant baseline and
// preserves mixed live FIFO order".
func TestJournalKeepsLiveFIFOOrder(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-fifo", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "live-follow-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "live-follow-attempt", Revision: 2, Index: 0, Time: 1,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "a"},
	})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 2 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	attempt := snapshot.AssistantStream.ActiveAttempt
	if attempt == nil || attempt.AttemptID != "live-follow-attempt" || attempt.NextIndex != 1 ||
		attempt.StartedAfterSeq != -1 || len(attempt.Stream) != 1 {
		t.Fatalf("active attempt = %#v", attempt)
	}
	nextFrame := agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "live-follow-attempt", Revision: 3, Index: 1, Time: 2,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "b"},
	}
	emitAssistant(h, live, nextFrame)
	message := journalAssistantMessage(t, s, "ab", 1, 1)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameEnd, AttemptID: "live-follow-attempt", Revision: 4, Index: 2,
		Outcome: &agent.AssistantOutcome{Kind: "committed", EventType: "assistant/message", Seq: message.Seq},
	})
	if wire := journalAssistantFrame(t, follow.next(t)); wire.Frame.Type != "chunk" || wire.Frame.Index != 1 {
		t.Fatalf("chunk frame = %#v", wire.Frame)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != message.Seq {
		t.Fatalf("message frame = %#v", entry)
	}
	if wire := journalAssistantFrame(t, follow.next(t)); wire.Frame.Type != "end" || wire.Frame.Revision != 4 {
		t.Fatalf("end frame = %#v", wire.Frame)
	}
}

// TestJournalForwardsRevisionOneAfterRestart ports "forwards revision one when
// the attached Agent lifecycle restarts after opening".
func TestJournalForwardsRevisionOneAfterRestart(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-restart", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "restart-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "restart-attempt", Revision: 2, Index: 0, Time: 101,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "old"},
	})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	if snapshot, ok := follow.next(t).(SessionFollowSnapshot); !ok || snapshot.AssistantStream == nil ||
		snapshot.AssistantStream.Revision != 2 {
		t.Fatalf("opening = %#v", snapshot)
	}
	h.root.Emit(agent.EventDisposed, agent.DisposedPayload{Agent: live})
	replacement := journalLiveAgent(h, s)
	emitAssistant(h, replacement, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "restart-attempt", Revision: 1, Turn: 2, Step: 1,
	})
	wire := journalAssistantFrame(t, follow.next(t))
	if wire.Frame.Type != "start" || wire.Frame.Revision != 1 || wire.Frame.StartedAfterSeq != -1 ||
		wire.Frame.Turn != 2 {
		t.Fatalf("replacement frame = %#v", wire.Frame)
	}
}

// TestJournalPublishesAnEmptyBaselineAfterARevisionGap ports "publishes an
// empty replacement baseline after an Agent frame revision gap".
func TestJournalPublishesAnEmptyBaselineAfterARevisionGap(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-gap", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "revision-gap-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "revision-gap-attempt", Revision: 3, Index: 0, Time: 101,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "after gap"},
	})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 3 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	if snapshot.AssistantStream.ActiveAttempt != nil {
		t.Fatalf("attempt survived the gap: %#v", snapshot.AssistantStream.ActiveAttempt)
	}
}

// TestJournalDropsAttemptsWithANonDenseIndex ports "drops active attempts when
// an Agent chunk index is not dense".
func TestJournalDropsAttemptsWithANonDenseIndex(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-dense", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "dense-index-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "dense-index-attempt", Revision: 2, Index: 1, Time: 101,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "out of order"},
	})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 2 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	if snapshot.AssistantStream.ActiveAttempt != nil {
		t.Fatalf("attempt survived the sparse index: %#v", snapshot.AssistantStream.ActiveAttempt)
	}
}

// TestJournalReusesAnUnchangedBaseline ports "reuses an unchanged Assistant
// baseline across follow openings".
func TestJournalReusesAnUnchangedBaseline(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-cached", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "cached-baseline-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	first := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer first.close(t)
	second := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer second.close(t)
	firstSnapshot, ok := first.next(t).(SessionFollowSnapshot)
	if !ok || firstSnapshot.AssistantStream == nil || firstSnapshot.AssistantStream.Revision != 1 {
		t.Fatalf("first opening = %#v", firstSnapshot)
	}
	secondSnapshot, ok := second.next(t).(SessionFollowSnapshot)
	if !ok || secondSnapshot.AssistantStream == nil {
		t.Fatalf("second opening = %#v", secondSnapshot)
	}
	if jsonOf(t, *secondSnapshot.AssistantStream) != jsonOf(t, *firstSnapshot.AssistantStream) {
		t.Fatalf("baselines differ: %s != %s",
			jsonOf(t, *firstSnapshot.AssistantStream), jsonOf(t, *secondSnapshot.AssistantStream))
	}
}

// TestJournalOpensAnEmptyBaselineBeforeFrames ports "opens an empty Assistant
// baseline before the target Agent emits frames".
func TestJournalOpensAnEmptyBaselineBeforeFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-before", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 0 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
}

// TestJournalFiltersAnotherSessionsFrames ports "filters Assistant frames from
// another Session out of the target follow".
func TestJournalFiltersAnotherSessionsFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	target := h.createSession(t, "journal-target", &session.SessionHeaderMeta{Cwd: "/target"})
	other := h.createSession(t, "journal-other", &session.SessionHeaderMeta{Cwd: "/other"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: target.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	if _, ok := follow.next(t).(SessionFollowSnapshot); !ok {
		t.Fatal("no opening frame")
	}
	emitAssistant(h, journalLiveAgent(h, other), agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "other-session-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	event, err := target.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != event.Seq {
		t.Fatalf("frame = %#v", entry)
	}
}

// TestJournalDoesNotReplayACoveredFrame ports "does not replay a buffered
// Assistant frame already represented by the opening baseline".
func TestJournalDoesNotReplayACoveredFrame(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-covered", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	entered := make(chan struct{})
	release := make(chan struct{})
	original := h.controller.history.observeSession
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		close(entered)
		<-release
		if original != nil {
			return original(sessionID, options)
		}
		query, _ := h.root.Get(sessionquery.Key)
		return query.ObserveSession(sessionID, options)
	}
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	<-entered
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "opening-cut-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	close(release)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 1 ||
		snapshot.AssistantStream.ActiveAttempt == nil ||
		snapshot.AssistantStream.ActiveAttempt.AttemptID != "opening-cut-attempt" {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "turn/start" {
		t.Fatalf("frame = %#v", entry)
	}
}

// TestJournalDoesNotReleaseAnOldLifecycleFrame ports "does not release an
// old-lifecycle frame after the opening baseline resets to revision one".
func TestJournalDoesNotReleaseAnOldLifecycleFrame(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-old-lifecycle", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "old-lifecycle", Revision: 1, Turn: 1, Step: 1,
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	original := h.controller.history.observeSession
	h.controller.history.observeSession = func(
		sessionID session.SessionID, options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error) {
		close(entered)
		<-release
		if original != nil {
			return original(sessionID, options)
		}
		query, _ := h.root.Get(sessionquery.Key)
		return query.ObserveSession(sessionID, options)
	}
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()}, AssistantStream: true,
	})
	defer follow.close(t)
	<-entered
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameChunk, AttemptID: "old-lifecycle", Revision: 2, Index: 0, Time: 101,
		Chunk: &llm.StreamChunk{Type: "text-delta", Index: 0, Text: "old lifecycle"},
	})
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "old-lifecycle", Revision: 1, Turn: 2, Step: 1,
	})
	close(release)
	snapshot, ok := follow.next(t).(SessionFollowSnapshot)
	if !ok || snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 1 {
		t.Fatalf("opening = %#v", snapshot.AssistantStream)
	}
	attempt := snapshot.AssistantStream.ActiveAttempt
	if attempt == nil || attempt.Turn != 2 || attempt.NextIndex != 0 || len(attempt.Stream) != 0 {
		t.Fatalf("attempt = %#v", attempt)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "turn/start" {
		t.Fatalf("frame = %#v", entry)
	}
}

// TestJournalKeepsAssistantFramesOutOfADurableFollower ports "keeps assistant
// frames out of a durable-only follower".
func TestJournalKeepsAssistantFramesOutOfADurableFollower(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-durable-only", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := journalLiveAgent(h, s)
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if snapshot, ok := follow.next(t).(SessionFollowSnapshot); !ok || snapshot.AssistantStream != nil {
		t.Fatalf("opening = %#v", snapshot)
	}
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameStart, AttemptID: "durable-only-attempt", Revision: 1, Turn: 1, Step: 1,
	})
	durable, err := s.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	emitAssistant(h, live, agent.AssistantStreamFrame{
		Type: agent.FrameEnd, AttemptID: "durable-only-attempt", Revision: 2, Index: 0,
		Outcome: &agent.AssistantOutcome{Kind: "abandoned"},
	})
	end, err := s.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != durable.Seq {
		t.Fatalf("first = %#v", entry)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != end.Seq {
		t.Fatalf("second = %#v", entry)
	}
}

// TestJournalFollowsRawToolEvents ports "follows raw tool events and preserves
// result metadata without a Tools service".
func TestJournalFollowsRawToolEvents(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-tools", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if _, ok := follow.next(t).(SessionFollowSnapshot); !ok {
		t.Fatal("no opening frame")
	}
	call, err := s.Append("tool/call", map[string]any{
		"turn": 1, "step": 1, "callId": "raw-call", "name": "custom", "arguments": "{malformed",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Append("tool/result", map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: "raw-call", Content: []llm.ContentBlock{llm.TextBlock("raw output")}, IsError: false,
		}),
		"meta": map[string]any{"nested": map[string]any{"count": 2}, "paths": []any{"a.ts", "b.ts"}},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != call.Seq {
		t.Fatalf("call = %#v", entry)
	}
	entry := journalEventEntry(t, follow.next(t))
	if entry.Event.Seq != result.Seq {
		t.Fatalf("result = %#v", entry)
	}
	if encoded := jsonOf(t, entry.Event.Data); !strings.Contains(encoded, `"count":2`) ||
		!strings.Contains(encoded, `"paths":["a.ts","b.ts"]`) {
		t.Fatalf("result data = %s", encoded)
	}
}

// TestJournalFollowsLiveResults ports "follows live results without rescanning
// Session history". DSH asserts the absence of a `snapshotEvents` rescan by
// spying; the Go journal pushes each committed event, and this case asserts
// both results arrive in order.
func TestJournalFollowsLiveResults(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-live-results", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if _, ok := follow.next(t).(SessionFollowSnapshot); !ok {
		t.Fatal("no opening frame")
	}
	if _, err := s.Append("tool/call", map[string]any{
		"turn": 1, "step": 1, "callId": "live-fast", "name": "term", "arguments": `{"cmd":"pwd"}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Seq != 0 {
		t.Fatalf("call = %#v", entry)
	}
	if _, err := s.Append("tool/result", map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: "live-fast", Content: []llm.ContentBlock{llm.TextBlock("ok")}, IsError: false,
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	entry := journalEventEntry(t, follow.next(t))
	if entry.Event.Seq != 1 || !strings.Contains(jsonOf(t, entry.Event.Data), `"callId":"live-fast"`) {
		t.Fatalf("result = %#v", entry)
	}
}

// TestJournalServesRawCallAndResultEntries ports "serves raw call and result
// entries without parsing tool arguments".
func TestJournalServesRawCallAndResultEntries(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-raw-entries", &session.SessionHeaderMeta{Cwd: "/workspace"})
	start, err := s.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call, err := s.Append("tool/call", map[string]any{
		"turn": 1, "step": 1, "callId": "history-call", "name": "custom", "arguments": "{broken",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Append("tool/result", map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: "history-call", Content: []llm.ContentBlock{llm.TextBlock("failed raw output")}, IsError: true,
		}),
		"meta": map[string]any{"persisted": true, "count": 3},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	through := int(s.Seq()) - 1
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []session.SessionSeq{start.Seq, call.Seq, result.Seq}
	if len(page.Records) != len(want) {
		t.Fatalf("records = %#v", page.Records)
	}
	for index, seq := range want {
		if page.Records[index].Event.Seq != seq {
			t.Fatalf("record %d = %d, want %d", index, page.Records[index].Event.Seq, seq)
		}
	}
}

// journalIntPtr boxes one int for the pagination table.
func journalIntPtr(value int) *int { return &value }

// journalPaginationCase is one DSH `it.each` pagination row.
type journalPaginationCase struct {
	name          string
	replies       []int
	beforeMessage *int
	firstTurn     int
	steering      bool
	minMessages   int
}

// TestJournalPaginatesOneContiguousTurnWindow ports "paginates $name in one
// contiguous Turn window" (all eight rows).
func TestJournalPaginatesOneContiguousTurnWindow(t *testing.T) {
	cases := []journalPaginationCase{
		{name: "two long Turns", replies: []int{9, 39, 39}, firstTurn: 2},
		{name: "the partial upper Turn and its predecessor", replies: []int{9, 39, 99}, beforeMessage: journalIntPtr(20), firstTurn: 2},
		{name: "an upper window beginning at its user message", replies: []int{9, 59, 59}, beforeMessage: journalIntPtr(0), firstTurn: 2},
		{name: "short Turns until 50 messages", replies: []int{9, 9, 9, 9, 9, 9}, firstTurn: 2},
		{name: "navigation until 200 messages", replies: []int{9, 49, 49, 49, 49}, firstTurn: 2, minMessages: 200},
		{name: "steering within one Turn", replies: []int{9, 39, 39}, firstTurn: 2, steering: true},
		{name: "exhausted history below both minima", replies: []int{9}, firstTurn: 1},
		{name: "the 500-message cap inside one Turn", replies: []int{9, 600}, firstTurn: 0},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			h := newTestHost(t, Options{})
			s := h.createSession(t, "journal-pagination", &session.SessionHeaderMeta{Cwd: "/workspace"})
			starts := []session.SessionEvent{}
			messages := [][]session.SessionEvent{}
			for index, count := range testCase.replies {
				turn := index + 1
				start, err := s.Append("turn/start", map[string]any{"turn": turn}, nil)
				if err != nil {
					t.Fatal(err)
				}
				starts = append(starts, start)
				rows := []session.SessionEvent{journalUserMessage(t, s, "prompt "+itoa(turn))}
				for step := 1; step <= count; step++ {
					rows = append(rows, journalAssistantMessage(t, s, "reply "+itoa(turn)+"/"+itoa(step), step, turn))
					if testCase.steering && index == len(testCase.replies)-1 && step%3 == 0 {
						rows = append(rows, journalUserMessage(t, s, "steering "+itoa(step)))
					}
				}
				messages = append(messages, rows)
				if _, err := s.Append("turn/end", map[string]any{
					"turn": turn, "reason": map[string]any{"kind": "completed"},
				}, nil); err != nil {
					t.Fatal(err)
				}
			}
			beforeSeq := int(s.Seq())
			if testCase.beforeMessage != nil {
				beforeSeq = int(messages[len(messages)-1][*testCase.beforeMessage].Seq)
			}
			through := int(s.Seq()) - 1
			maxMessages := 500
			minMessages := testCase.minMessages
			if minMessages == 0 {
				minMessages = 50
			}
			turnWindow := &TurnWindow{MinMessages: minMessages, MinTurns: 2}
			page, err := h.controller.Page(nil, SessionPageRequest{
				Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
				ThroughSeq: &through, BeforeSeq: &beforeSeq,
				MaxMessages: &maxMessages, TurnWindow: turnWindow,
			})
			if err != nil {
				t.Fatal(err)
			}
			expectedStart := 0
			if testCase.firstTurn > 0 {
				expectedStart = int(starts[testCase.firstTurn-1].Seq)
			} else {
				lastTurn := messages[len(messages)-1]
				expectedStart = int(lastTurn[len(lastTurn)-500].Seq)
			}
			if len(page.Records) != beforeSeq-expectedStart {
				t.Fatalf("records = %d, want %d", len(page.Records), beforeSeq-expectedStart)
			}
			for index := range page.Records {
				if page.Records[index].Event.Seq != session.SessionSeq(expectedStart+index) {
					t.Fatalf("record %d = %d", index, page.Records[index].Event.Seq)
				}
			}
			if page.HasMore != (expectedStart > 0) {
				t.Fatalf("hasMore = %v", page.HasMore)
			}
			if testCase.firstTurn == 0 {
				count := 0
				for _, record := range page.Records {
					if record.Event.Type == "user/message" || record.Event.Type == "assistant/message" {
						count++
					}
					if record.Event.Type == "user/message" {
						t.Fatal("the 500-message cap window must not include a user message")
					}
				}
				if count != 500 {
					t.Fatalf("message events = %d, want 500", count)
				}
			} else {
				if page.Records[0].Event.Type != "turn/start" {
					t.Fatalf("first record = %s", page.Records[0].Event.Type)
				}
				firstUser := messages[testCase.firstTurn-1][0].Seq
				found := false
				for _, record := range page.Records {
					if record.Event.Seq == firstUser {
						found = true
						break
					}
				}
				if !found {
					t.Fatal("the window does not include its first user message")
				}
			}
			if testCase.beforeMessage == nil {
				follow := startWebFollow(h.controller.web, SessionFollowRequest{
					Address:     SessionAddress{Kind: AddressSession, SessionID: s.ID()},
					MaxMessages: &maxMessages, TurnWindow: turnWindow,
				})
				defer follow.close(t)
				snapshot, ok := follow.next(t).(SessionFollowSnapshot)
				if !ok || snapshot.HasMore != page.HasMore || len(snapshot.Records) != len(page.Records) {
					t.Fatalf("follow opening = %#v", snapshot)
				}
			}
		})
	}
}

// TestJournalCountsOnlyAppendOriginMessages ports "counts only append-origin
// messages toward maxMessages and keeps each compaction summary with its
// replacement".
func TestJournalCountsOnlyAppendOriginMessages(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-compaction-page", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	first := journalUserMessage(t, s, "first prompt")
	journalAssistantMessage(t, s, "first reply", 1, 1)
	third := journalUserMessage(t, s, "second prompt")
	journalAssistantMessage(t, s, "second reply", 2, 1)
	shadowed := []any{float64(first.Seq), float64(first.Seq) + 1, float64(third.Seq)}
	summary, err := s.Append("compaction/summary", map[string]any{
		"summary":            []any{map[string]any{"type": "text", "text": "summary"}},
		"shadowedRange":      map[string]any{"start": float64(first.Seq), "end": float64(third.Seq)},
		"shadowedSeqs":       shadowed,
		"shadowedTokenCount": 0, "provider": "p", "model": "m",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := s.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("<context_checkpoint>summary</context_checkpoint>")},
		llm.MessageSource{Kind: "compact-checkpoint", Raw: []byte(`{"kind":"compact-checkpoint","compactionId":"journal-compaction"}`)},
	), &session.SurfaceIntent{
		SurfaceOp:       session.ReplaceOp(first.Seq, third.Seq),
		SourceEventSeqs: []session.SessionSeq{first.Seq, first.Seq + 1, third.Seq, summary.Seq},
	})
	if err != nil {
		t.Fatal(err)
	}
	through := int(s.Seq()) - 1
	maxMessages := 2
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, MaxMessages: &maxMessages,
	})
	if err != nil {
		t.Fatal(err)
	}
	seqs := []session.SessionSeq{}
	messageSeqs := []session.SessionSeq{}
	for _, record := range page.Records {
		seqs = append(seqs, record.Event.Seq)
		if record.Event.Type == "user/message" || record.Event.Type == "assistant/message" {
			messageSeqs = append(messageSeqs, record.Event.Seq)
		}
	}
	wantMessages := []session.SessionSeq{third.Seq, third.Seq + 1, checkpoint.Seq}
	if jsonOf(t, messageSeqs) != jsonOf(t, wantMessages) {
		t.Fatalf("message seqs = %v, want %v", messageSeqs, wantMessages)
	}
	if !page.HasMore {
		t.Fatal("hasMore = false")
	}
	summaryIndex := -1
	for index, seq := range seqs {
		if seq == summary.Seq {
			summaryIndex = index
		}
	}
	if summaryIndex < 0 || summaryIndex+1 >= len(seqs) || seqs[summaryIndex+1] != summary.Seq+1 {
		t.Fatalf("summary record = %v (index %d)", seqs, summaryIndex)
	}
	for index := range seqs {
		if seqs[index] != third.Seq+session.SessionSeq(index) {
			t.Fatalf("page is not contiguous: %v", seqs)
		}
	}
}

// TestJournalPaginatesALargeEmbeddedStream ports "paginates a message with a
// large embedded stream without expanding physical records". DSH's `Math.min`
// spy guards against a variadic minimum in the slice math; Go computes
// two-argument minima, and this case asserts the single-record page.
func TestJournalPaginatesALargeEmbeddedStream(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-large-stream", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("step/start", map[string]any{"turn": 1, "step": 1}, nil); err != nil {
		t.Fatal(err)
	}
	texts := make([]string, 128)
	for index := range texts {
		texts[index] = "x"
	}
	dt := make([]int, 127)
	message, err := s.Append("assistant/message", map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateAssistantMessage(
			[]llm.ContentBlock{llm.TextBlock(strings.Repeat("x", len(texts)))},
			llm.AssistantProviderMetadata{Provider: "p", Model: "m"},
		),
		"stream": []any{map[string]any{
			"type": "text-chunks", "time0": 1, "index": 0, "dt": dt, "texts": texts,
		}},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	through := int(message.Seq)
	maxMessages := 1
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, MaxMessages: &maxMessages,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || page.Records[0].Event.Seq != message.Seq || !page.HasMore {
		t.Fatalf("page = %#v", page)
	}
}

// TestJournalKeepsAnEarlierDeclaredSource ports "keeps an earlier declared
// source on the same message-aligned page".
func TestJournalKeepsAnEarlierDeclaredSource(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-source", &session.SessionHeaderMeta{Cwd: "/workspace"})
	source, err := s.Append("request/context", map[string]any{"provider": "p", "model": "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	laterSource, err := s.Append("request/context", map[string]any{"provider": "p", "model": "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	message, err := s.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("with source")}, llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{
		SurfaceOp:       session.AppendOp,
		SourceEventSeqs: []session.SessionSeq{source.Seq, laterSource.Seq},
	})
	if err != nil {
		t.Fatal(err)
	}
	through := int(message.Seq)
	maxMessages := 1
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through, MaxMessages: &maxMessages,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []session.SessionSeq{source.Seq, laterSource.Seq, message.Seq}
	got := make([]session.SessionSeq, len(page.Records))
	for index, record := range page.Records {
		got[index] = record.Event.Seq
	}
	if jsonOf(t, got) != jsonOf(t, want) || page.HasMore {
		t.Fatalf("page = %v hasMore=%v", got, page.HasMore)
	}
}

// TestJournalKeepsCompactRunsNested ports "keeps compact reasoning and tool-call
// runs nested in one attempt event".
func TestJournalKeepsCompactRunsNested(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-packed", &session.SessionHeaderMeta{Cwd: "/workspace"})
	attempt, err := s.Append("assistant/attempt", map[string]any{
		"turn": 1, "step": 1,
		"stream": []any{
			map[string]any{"type": "reasoning-chunks", "time0": 1, "index": 0, "dt": []any{1, 1}, "texts": []any{"r0", "r1", "r2"}},
			map[string]any{"type": "tool-call-chunks", "time0": 4, "index": 1, "id": "packed-call", "dt": []any{1, 1}, "args": []any{"a0", "a1", "a2"}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	through := int(s.Seq()) - 1
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: s.ID()},
		ThroughSeq: &through,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || page.Records[0].Event.Seq != attempt.Seq {
		t.Fatalf("page = %#v", page)
	}
	if encoded := jsonOf(t, page.Records[0].Event.Data); !strings.Contains(encoded, `"reasoning-chunks"`) ||
		!strings.Contains(encoded, `"tool-call-chunks"`) {
		t.Fatalf("attempt = %s", encoded)
	}
}

// TestJournalFollowsAResultAfterTurnEnd ports "follows a result after turn/end
// without reading the addressed Session log".
func TestJournalFollowsAResultAfterTurnEnd(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "journal-late-result", &session.SessionHeaderMeta{Cwd: "/workspace"})
	follow := startWebFollow(h.controller.web, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: s.ID()},
	})
	defer follow.close(t)
	if _, ok := follow.next(t).(SessionFollowSnapshot); !ok {
		t.Fatal("no opening frame")
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "turn/start" {
		t.Fatalf("start = %#v", entry)
	}
	if _, err := s.Append("tool/call", map[string]any{
		"turn": 1, "step": 1, "callId": "c-late", "name": "term", "arguments": `{"cmd":"tail"}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "tool/call" {
		t.Fatalf("call = %#v", entry)
	}
	if _, err := s.Append("turn/end", map[string]any{
		"turn": 1, "reason": map[string]any{"kind": "completed"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "turn/end" {
		t.Fatalf("end = %#v", entry)
	}
	if _, err := s.Append("tool/result", map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID: "c-late", Content: []llm.ContentBlock{llm.TextBlock("ok")}, IsError: false,
		}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if entry := journalEventEntry(t, follow.next(t)); entry.Event.Type != "tool/result" {
		t.Fatalf("result = %#v", entry)
	}
}

// ensure the imports used by later additions stay referenced.
var _ = time.Second
