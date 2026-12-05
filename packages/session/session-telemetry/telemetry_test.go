// Port of DSH packages/session/session-telemetry/tests/telemetry.spec.ts
// (selected cases; see PARITY.md).

package sessiontelemetry

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func onDemand() *SessionTelemetryCaptureOptions {
	return &SessionTelemetryCaptureOptions{Capture: CaptureOnDemand}
}

func seqPtr(seq session.SessionSeq) *session.SessionSeq { return &seq }

func assistantMessage(t *testing.T, s *session.Session, turn, step int, text string) {
	t.Helper()
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{Turn: turn, Step: step, Message: message, Stream: []llm.AssistantStreamRecord{}}, appendIntent)
}

func turnEnd(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil)
}

func TestHandsEveryAppendedEventOverWithEnvelopeAndClonedBody(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("cap", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	userMessage(t, s, "hello")
	ledger := h.backend.ledger()
	start, message := ledger[0], ledger[1]
	if !reflect.DeepEqual(start.Attributes, Attributes{{"session.id", "cap"}, {"session.format_version", session.SessionFormatVersion}, {"event.type", "turn/start"}, {"event.seq", 0}}) {
		t.Fatalf("%v", start.Attributes)
	}
	logged := s.Events()
	if start.Time != logged[0].Time || start.Severity != SeverityInfo {
		t.Fatalf("%+v", start)
	}
	if seq, _ := message.Attributes.Get("event.seq"); seq != 1 {
		t.Fatal(seq)
	}
	// Deep-copy isolation: mutating the handed-off body never reaches the log.
	body := message.Body.(*sf.Object)
	body.Set("content", "tampered")
	if text := bodyText(t, logged[1].Data); !strings.Contains(text, `"text":"hello"`) {
		t.Fatal(text)
	}
	envelope := message.SourceEvent.Envelope
	if message.SourceEvent.SessionID != "cap" || envelope.Has("data") ||
		envelope.At("type") != "user/message" || bodyText(t, envelope.At("surfaceOp")) != `"append"` {
		t.Fatal(bodyText(t, envelope))
	}
	envelope.Set("time", 0)
	if s.Events()[1].Time == 0 {
		t.Fatal("envelope aliases the log")
	}
}

func TestCapturesLiveHeaderWithoutReplayingWithheldEvents(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("live-header", nil)
	rule, err := OnRecord(h.root, func(*SessionTelemetryRecord, func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		panic(errors.New("withheld"))
	})
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	rule.Dispose()
	mustAppend(t, s, session.EventRequestHeader, sf.NewObject(
		"header", sf.NewObject("config", sf.NewObject("provider", "mock", "model", "mock")), "reason", "initial"), nil)
	if got := types(h.backend.ledger()); !reflect.DeepEqual(got, []string{"request/header"}) {
		t.Fatal(got)
	}
}

func TestStampsHeaderFactsOnEveryRecord(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	cwd, parent := "/tmp/proj", session.SessionID("parent")
	s := h.create("child", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd, ParentSession: parent}})
	appendTurn(t, s)
	for _, record := range h.backend.ledger() {
		version, _ := record.Attributes.Get("session.format_version")
		gotCwd, _ := record.Attributes.Get("session.cwd")
		gotParent, _ := record.Attributes.Get("session.parent_id")
		if version != session.SessionFormatVersion || gotCwd != cwd || gotParent != "parent" {
			t.Fatalf("%v", record.Attributes)
		}
	}
}

func TestMapsOutcomeFlagsToSeverity(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("severity", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	mustAppend(t, s, "telemetry-test/opaque", sf.NewObject("payload", sf.NewObject("nested", sf.Arr())), nil)
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndError, Error: &llm.LlmFailure{Message: "boom", Code: "UNKNOWN"}}}, nil)
	got := [][2]string{}
	for _, record := range h.backend.ledger() {
		eventType, _ := record.Attributes.Get("event.type")
		got = append(got, [2]string{eventType.(string), record.Severity})
	}
	want := [][2]string{{"turn/start", "info"}, {"telemetry-test/opaque", "info"}, {"turn/end", "error"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	toolResult := func(isError bool) session.SessionEvent {
		message := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "c1", Content: []llm.ContentBlock{}, IsError: isError})
		encoded, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		data, err := sf.ParseJSON([]byte(`{"turn":1,"step":1,"message":` + string(encoded) + `}`))
		if err != nil {
			t.Fatal(err)
		}
		return session.SessionEvent{Type: session.EventToolResult, Data: data}
	}
	if severityOf(toolResult(true)) != SeverityError || severityOf(toolResult(false)) != SeverityInfo {
		t.Fatal("tool/result severity")
	}
}

func TestPassesUnknownMergedEventTypesThroughUnchanged(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("opaque", nil)
	mustAppend(t, s, "telemetry-test/opaque", sf.NewObject("payload", sf.NewObject("nested", sf.Arr("a", "b"))), nil)
	record := h.backend.ledger()[0]
	if eventType, _ := record.Attributes.Get("event.type"); eventType != "telemetry-test/opaque" || record.Severity != SeverityInfo ||
		bodyText(t, record.Body) != `{"payload":{"nested":["a","b"]}}` {
		t.Fatalf("%+v", record)
	}
}

func TestOnDemandCapturesOnePrefixAtATime(t *testing.T) {
	h := setup(t, &fakeBackend{}, onDemand())
	s := h.create("on-demand-prefix", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	userMessage(t, s, "hello")
	assistantMessage(t, s, 1, 1, "first")
	boundary := s.Events()[2].Seq
	assistantMessage(t, s, 1, 2, "second")
	turnEnd(t, s, 1)
	if len(h.backend.snapshot()) != 0 {
		t.Fatal("captured before request")
	}
	h.coordinator.CaptureSession(s, &boundary)
	if got := types(h.backend.ledger()); !reflect.DeepEqual(got, []string{"turn/start", "user/message", "assistant/message"}) {
		t.Fatal(got)
	}
	h.coordinator.CaptureSession(s, nil)
	h.coordinator.CaptureSession(s, nil)
	if got := seqs(h.backend.ledger()); !reflect.DeepEqual(got, []any{0, 1, 2, 3, 4}) {
		t.Fatal(got)
	}
}

func TestOnDemandIncludesInheritedHistoryOnlyWhenRequested(t *testing.T) {
	h := setup(t, &fakeBackend{}, &SessionTelemetryCaptureOptions{Capture: CaptureOnDemand, IncludeHistory: true})
	parent := h.create("history-parent", nil)
	appendTurn(t, parent)
	child, err := h.sessions.Fork(h.root, parent, nil, "history-child")
	if err != nil {
		t.Fatal(err)
	}
	events := child.Events()
	boundary := events[len(events)-1]
	mustAppend(t, child, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	h.coordinator.CaptureSession(child, &boundary.Seq)
	h.coordinator.CaptureSession(child, &boundary.Seq)
	want := []any{}
	for seq := 0; seq <= int(boundary.Seq); seq++ {
		want = append(want, seq)
	}
	if got := seqs(h.backend.ledger()); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	for _, record := range h.backend.ledger() {
		if id, _ := record.Attributes.Get("session.id"); id != "history-child" {
			t.Fatal(id)
		}
	}
}

func TestOnDemandRunsCurrentlyMountedPolicy(t *testing.T) {
	h := setup(t, &fakeBackend{}, onDemand())
	s := h.create("on-demand-redacted", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	rule, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		record := *next()
		record.Body = sf.NewObject("scrubbed", true)
		return &record
	})
	if err != nil {
		t.Fatal(err)
	}
	h.coordinator.CaptureSession(s, nil)
	rule.Dispose()
	turnEnd(t, s, 1)
	h.coordinator.CaptureSession(s, nil)
	ledger := h.backend.ledger()
	if bodyText(t, ledger[0].Body) != `{"scrubbed":true}` || bodyText(t, ledger[1].Body) != `{"turn":1,"reason":{"kind":"completed"}}` {
		t.Fatal(bodyText(t, ledger[0].Body), bodyText(t, ledger[1].Body))
	}
}

func TestOnDemandContainsEachBackendFailure(t *testing.T) {
	reject := 1
	h := setup(t, &fakeBackend{rejectSeq: &reject}, onDemand())
	s := h.create("on-demand-failure", nil)
	appendTurn(t, s)
	h.coordinator.CaptureSession(s, nil)
	if got := seqs(h.backend.ledger()); !reflect.DeepEqual(got, []any{0, 2}) {
		t.Fatal(got)
	}
	if len(h.logs.snapshot()) == 0 {
		t.Fatal("no warning")
	}
}

func TestOnDemandRegistersNoContinuousListeners(t *testing.T) {
	h := setup(t, &fakeBackend{}, onDemand())
	calls := 0
	if _, err := OnRecord(h.root, func(_ *SessionTelemetryRecord, next func() *SessionTelemetryRecord) *SessionTelemetryRecord {
		calls++
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("on-demand-ledger-only", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	if _, err := h.sessions.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	agent.EmitAgentEvent(h.root, agenttest.WithSession(h.root, s), agent.EventError, agent.ErrorPayload{Turn: 1, Step: 1, Error: errors.New("local only")})
	if h.backend.flushes != 0 || len(h.backend.snapshot()) != 0 || calls != 0 {
		t.Fatal(h.backend.flushes, len(h.backend.snapshot()), calls)
	}
	h.coordinator.CaptureSession(s, nil)
	if calls != 1 {
		t.Fatal(calls)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	for _, record := range h.backend.snapshot() {
		if record.Channel != ChannelLedger {
			t.Fatal(record.Channel)
		}
	}
}

func TestCapturesChildOwnedForkMarker(t *testing.T) {
	for _, capture := range []SessionTelemetryCapture{CaptureLive, CaptureOnDemand} {
		t.Run(string(capture), func(t *testing.T) {
			h := setup(t, &fakeBackend{}, &SessionTelemetryCaptureOptions{Capture: capture})
			parent := h.create("fork-parent", nil)
			appendTurn(t, parent)
			child, err := h.sessions.Fork(h.root, parent, nil, "fork-child")
			if err != nil {
				t.Fatal(err)
			}
			own := child.Events()[child.InheritedEventCount():]
			ownSeqs := []any{}
			for _, event := range own {
				ownSeqs = append(ownSeqs, int(event.Seq))
			}
			captured := func() []*SessionTelemetryRecord {
				out := []*SessionTelemetryRecord{}
				for _, record := range h.backend.ledger() {
					if id, _ := record.Attributes.Get("session.id"); id == "fork-child" {
						out = append(out, record)
					}
				}
				return out
			}
			want := ownSeqs
			if capture == CaptureOnDemand {
				want = []any{}
			}
			if got := seqs(captured()); !reflect.DeepEqual(got, want) {
				t.Fatal(got, want)
			}
			h.coordinator.CaptureSession(child, nil)
			h.coordinator.CaptureSession(child, nil)
			if got := seqs(captured()); !reflect.DeepEqual(got, ownSeqs) {
				t.Fatal(got)
			}
			if err := h.fiber.Dispose(); err != nil {
				t.Fatal(err)
			}
			second := &fakeBackend{}
			h.backend = second
			h.mount(&SessionTelemetryCaptureOptions{Capture: capture})
			h.coordinator.CaptureSession(child, nil)
			if len(second.ledger()) != 0 {
				t.Fatal(seqs(second.ledger()))
			}
			next := mustAppend(t, child, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
			h.coordinator.CaptureSession(child, nil)
			if got := seqs(second.ledger()); !reflect.DeepEqual(got, []any{int(next.Seq)}) {
				t.Fatal(got)
			}
		})
	}
}

func TestStampsSeedLengthFromExactCut(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	parent := h.create("stitch-parent", nil)
	appendTurn(t, parent)
	events := parent.Events()
	inherited := session.SessionLogOffset(len(events))
	parentID := session.SessionID("stitch-parent")
	seeded := true
	child := h.create("stitch-child", &session.CreateSessionOptions{
		Seed: slices.Clone(events), InheritedEventCount: &inherited,
		Meta: &session.SessionHeaderMeta{ParentSession: parentID, IsSeeded: seeded},
	})
	mustAppend(t, child, session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	for _, record := range h.backend.ledger() {
		if id, _ := record.Attributes.Get("session.id"); id == "stitch-child" {
			parent, _ := record.Attributes.Get("session.parent_id")
			length, _ := record.Attributes.Get("session.seed_length")
			if parent != "stitch-parent" || length != len(events) {
				t.Fatal(record.Attributes)
			}
			return
		}
	}
	t.Fatal("no child record")
}

func TestResumesFromHandoffCursorAcrossReAdoption(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("hmr", nil)
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	assistantMessage(t, s, 1, 1, "first")
	if len(h.backend.ledger()) != 2 {
		t.Fatal(len(h.backend.ledger()))
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	// The reload window: appends while no telemetry listener is registered.
	assistantMessage(t, s, 1, 2, "mid-step continuation")
	turnEnd(t, s, 1)
	second := &fakeBackend{}
	h.backend = second
	h.mount(nil)
	if got := types(second.ledger()); !reflect.DeepEqual(got, []string{"assistant/message", "turn/end"}) || !reflect.DeepEqual(seqs(second.ledger()), []any{2, 3}) {
		t.Fatal(got)
	}
}

func TestReplaysPastARejectedRecordOnAdoption(t *testing.T) {
	root := setup(t, &fakeBackend{}, onDemand())
	s := root.create("partial", nil)
	appendTurn(t, s)
	reject := 1
	backend := &fakeBackend{rejectSeq: &reject}
	root.backend = backend
	root.mount(nil)
	if got := seqs(backend.ledger()); !reflect.DeepEqual(got, []any{0, 2}) {
		t.Fatal(got)
	}
	if len(root.logs.snapshot()) == 0 {
		t.Fatal("no warning")
	}
}

func TestForwardsFlushHintOnlyForAdoptedSessions(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("flush", nil)
	if _, err := h.sessions.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if h.backend.flushes != 1 {
		t.Fatal(h.backend.flushes)
	}
	stranger, err := h.sessions.Prepare("stranger", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.coordinator.hintFlush(stranger)
	if h.backend.flushes != 1 {
		t.Fatal(h.backend.flushes)
	}
}

func TestEmitsShutdownRecordsBeforeBackendShutdown(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	h.create("s1", nil)
	h.create("s2", nil)
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.backend.calls, []string{"emit:shutdown", "emit:shutdown", "shutdown"}) {
		t.Fatal(h.backend.calls)
	}
	ids := []string{}
	for _, record := range h.backend.ops() {
		id, _ := record.Attributes.Get("session.id")
		ids = append(ids, id.(string))
		if _, ok := record.Attributes.Get("event.seq"); ok || record.Severity != SeverityInfo {
			t.Fatal(record.Attributes)
		}
	}
	if !reflect.DeepEqual(ids, []string{"s1", "s2"}) {
		t.Fatal(ids)
	}
}

func TestEmitsShutdownMarkerAtSessionDisposalEdge(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	h.create("survivor", nil)
	owner, err := h.root.Plugin(pluginFunc{name: "owner", inject: []string{"sessions"}, apply: func(ctx cordis.Context) error {
		_, err := h.sessions.Create(ctx, "ephemeral", nil)
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}
	opsIDs := func() []any {
		out := []any{}
		for _, record := range h.backend.ops() {
			id, _ := record.Attributes.Get("session.id")
			out = append(out, id)
		}
		return out
	}
	if got := opsIDs(); !reflect.DeepEqual(got, []any{"ephemeral"}) {
		t.Fatal(got)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := opsIDs(); !reflect.DeepEqual(got, []any{"ephemeral", "survivor"}) {
		t.Fatal(got)
	}
}

func TestWarnsWhenBackendShutdownFails(t *testing.T) {
	h := setup(t, &fakeBackend{shutdownError: errors.New("exporter unreachable")}, nil)
	h.create("x", nil)
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(h.logs.snapshot(), func(message string) bool { return strings.Contains(message, "shutdown failed") }) {
		t.Fatal(h.logs.snapshot())
	}
}

func TestContainsEmitFailuresAndHeals(t *testing.T) {
	h := setup(t, &fakeBackend{}, nil)
	s := h.create("heal", nil)
	h.backend.emitError = errors.New("backend broke")
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	if len(h.logs.snapshot()) == 0 {
		t.Fatal("no warning")
	}
	h.backend.emitError = nil
	turnEnd(t, s, 1)
	if got := types(h.backend.ledger()); !reflect.DeepEqual(got, []string{"turn/end"}) {
		t.Fatal(got)
	}
}

type namedError struct{}

func (namedError) Error() string { return "adapter exploded" }
func (namedError) Name() string  { return "TypeError" }

func TestRelaysAgentErrorAsOpsRecord(t *testing.T) {
	for _, tc := range []struct {
		err           error
		name, message string
	}{{namedError{}, "TypeError", "adapter exploded"}, {errors.New("plain failure"), "Error", "plain failure"}} {
		h := setup(t, &fakeBackend{}, nil)
		s := h.create("erring", nil)
		stub := agenttest.WithSession(h.root, s)
		stub.SetID("agent-1")
		agent.EmitAgentEvent(h.root, stub, agent.EventError, agent.ErrorPayload{Turn: 3, Step: 2, Error: tc.err})
		ops := h.backend.ops()
		if len(ops) != 1 || ops[0].Severity != SeverityError {
			t.Fatalf("%+v", ops)
		}
		want := Attributes{{"telemetry.op", "agent-error"}, {"session.id", "erring"}, {"agent.id", "agent-1"}, {"error.name", tc.name}, {"turn", 3}, {"step", 2}}
		if !reflect.DeepEqual(ops[0].Attributes, want) || bodyText(t, ops[0].Body) != `{"name":"`+tc.name+`","message":"`+tc.message+`"}` {
			t.Fatalf("%v %s", ops[0].Attributes, bodyText(t, ops[0].Body))
		}
	}
}
