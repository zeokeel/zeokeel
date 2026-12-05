// Port of DSH packages/llm/token-meter/tests/measurement-projection.spec.ts.
//
// Recovery facts survive JSON checkpoints while positional prices are rebuilt
// independently.

package tokenmeter

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// measurementPrefix builds the spec's three-event prefix.
func measurementPrefix(t *testing.T, s *session.Session) *session.Session {
	t.Helper()
	appendUser(t, s, "question")
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{
		Reason: session.HeaderInitial,
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "test", Model: "test"}},
	}, nil)
	return s
}

// measurementAnswer logs the spec's successful answer.
func measurementAnswer(t *testing.T, s *session.Session) {
	t.Helper()
	usageValue := llm.TokenUsage{InputTokens: 1000, OutputTokens: 10}
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("answer")},
		llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: chunkStream(), Message: message, Usage: &usageValue,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
}

func TestMeasurementRestoresAnOpenStepAndFoldsTheSuffix(t *testing.T) {
	h := newHarness(t)
	s := measurementPrefix(t, h.session)
	if _, err := h.meter.Measure(s, nil); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := h.reg.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint = roundTripCheckpoint(t, checkpoint)
	cut := s.Seq()
	measurementAnswer(t, s)
	expected, err := h.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}

	events := s.Events()
	restored, err := session.RestoreSession(s.ID(), events, s.Header(), 0, session.SeedDetached, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.reg.Hydrate(restored, checkpoint, events[int(cut):], cut); err != nil {
		t.Fatal(err)
	}
	got, err := h.meter.Measure(restored, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, got.LogRevision, restored.Seq())
	expected.LogRevision = restored.Seq()
	eq(t, got, expected)
	// The measurement unit is host-only: it never enters a client snapshot.
	snapshot, err := h.reg.Snapshot(restored, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snapshot.Values[KeyTokenMeasurement]; ok {
		t.Fatal("tokenMeasurement reached a client snapshot")
	}
}

func TestMeasurementKeepsUnrelatedProjectionsForInvalidHistory(t *testing.T) {
	h := newHarness(t)
	s := h.session
	changed := []string{}
	if _, err := h.reg.OnChanged(h.ctx, func(_ *session.Session, key sp.ProjectionKey, _ any, _ session.SessionSeq) {
		changed = append(changed, key)
	}); err != nil {
		t.Fatal(err)
	}
	usageValue := llm.TokenUsage{InputTokens: 1000, OutputTokens: 10}
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("answer")},
		llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Stream: chunkStream(), Message: message, Usage: &usageValue,
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	eq(t, containsText(changed, KeyTokenUsage), true)
	if _, err := h.reg.Snapshot(s, nil); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := h.reg.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.reg.Restore(roundTripCheckpoint(t, checkpoint), nil, s.Seq(), s.Header(), s.InheritedEventCount()); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	expectRepeatedFailure(t, h.meter, s, "no matching step/start event")
	mustAppend(t, s, session.EventStepStart, session.StepData{Turn: 2, Step: 1}, nil)
	if _, err := h.reg.Checkpoint(s); err != nil {
		t.Fatal(err)
	}
	expectRepeatedFailure(t, h.meter, s, "no matching step/start event")
}

func TestMeasurementRoundTripsProviderUsageVerbatim(t *testing.T) {
	s := measurementPrefix(t, detached(t, "measurement-checkpoint", nil))
	rawUsage := json.RawMessage(`{"inputTokens":1000,"outputTokens":-1,"providerDetail":{"total":7}}`)
	envelope := `{"type":"assistant/message","seq":3,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],` +
		`"usage":` + string(rawUsage) + `,"message":{"id":"m","role":"assistant","content":[],` +
		`"source":{"kind":"model","provider":"test","model":"test"}}}}`
	event := eventValue(t, envelope)
	state := MeasurementProjectionDefinition.Init(s.Header(), 0)
	for _, existing := range s.Events() {
		state = MeasurementProjectionDefinition.Apply(state, existing)
	}
	state = MeasurementProjectionDefinition.Apply(state, event)
	if state.Anchor == nil {
		t.Fatal("no anchor recorded")
	}
	eq(t, jsonOf(t, state.Anchor.Usage), string(rawUsage))

	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := measurementStateSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, jsonOf(t, decoded), string(raw))
}

func TestMeasurementKeepsStreamDecodeErrorsLocal(t *testing.T) {
	h, s := seededHarness(t, "malformed-stream",
		`{"type":"step/start","seq":0,"time":0,"data":{"turn":1,"step":1}}`,
		`{"type":"request/header","seq":1,"time":0,"data":{"reason":"initial","header":{"config":{"provider":"test","model":"test"}}}}`)
	malformed := `{"type":"assistant/message","seq":2,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,` +
		`"usage":{"inputTokens":1000,"outputTokens":10},"stream":[{"type":"unsupported"}],` +
		`"message":{"id":"m","role":"assistant","content":[],"source":{"kind":"model","provider":"test","model":"test"}}}}`
	// The durable malformed stream entered at the existing append boundary; the
	// Go session carries it in the seed instead of an unchecked live append.
	appendRaw(t, s, malformed)
	if _, err := h.reg.Snapshot(s, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.reg.Checkpoint(s); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		_, err := h.meter.Measure(s, nil)
		if err == nil || !strings.Contains(err.Error(), "unreachable variant in assembleAssistantStream") {
			t.Fatalf("attempt %d: unexpected error %v", attempt, err)
		}
	}
}

func TestMeasurementRetainsOnlyStepCoordinates(t *testing.T) {
	s := seeded(t, "measurement-step-diagnostics",
		`{"type":"step/start","seq":0,"time":0,"data":{"turn":-1.5,"step":0.5,"diagnostic":"not measurement state"}}`)
	events := s.Events()
	state := MeasurementProjectionDefinition.Apply(MeasurementProjectionDefinition.Init(s.Header(), 0), events[0])
	if state.StepStart == nil {
		t.Fatal("no step recorded")
	}
	eq(t, *state.StepStart, MeasurementStep{Turn: -1.5, Step: 0.5})
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := measurementStateSchema(raw); err != nil {
		t.Fatal(err)
	}
}

func TestMeasurementRebuildsDistinctHeadersAfterRecovery(t *testing.T) {
	h := newHarness(t)
	s := measurementPrefix(t, h.session)
	measurementAnswer(t, s)
	anchorHeader := session.EpochHeader{Config: llm.LlmCallConfig{Provider: "test", Model: "test"}}
	mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{
		Reason: session.HeaderChange, Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "test", Model: "next"}},
	}, nil)
	expected, err := h.meter.Measure(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	anchored, err := h.meter.Measure(s, &anchorHeader)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := roundTripCheckpoint(t, mustCheckpoint(t, h, s))
	events := s.Events()
	restored, err := session.RestoreSession(s.ID(), events, s.Header(), 0, session.SeedDetached, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.reg.Hydrate(restored, checkpoint, nil, s.Seq()); err != nil {
		t.Fatal(err)
	}
	got, err := h.meter.Measure(restored, nil)
	if err != nil {
		t.Fatal(err)
	}
	expected.LogRevision = restored.Seq()
	eq(t, got, expected)
	gotAnchored, err := h.meter.Measure(restored, &anchorHeader)
	if err != nil {
		t.Fatal(err)
	}
	anchored.LogRevision = restored.Seq()
	eq(t, gotAnchored, anchored)
}

func TestMeasurementCheckpointFieldsAreIndependentOfMessageCount(t *testing.T) {
	h := newHarness(t)
	s := measurementPrefix(t, h.session)
	measurementAnswer(t, s)
	initial := mustCheckpoint(t, h, s)[KeyTokenMeasurement].Val
	for index := 0; index < 300; index++ {
		appendUser(t, s, strings.Repeat("message", index+1))
	}
	state := mustCheckpoint(t, h, s)[KeyTokenMeasurement].Val
	eq(t, string(state), string(initial))
	decoded, err := measurementStateSchema(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(state) >= 200 {
		t.Fatalf("checkpoint state is %d bytes, want < 200", len(state))
	}
	eq(t, jsonOf(t, decoded),
		`{"headerSeq":2,"stepStart":null,"anchor":{"headerSeq":2,"assistantTokens":0,"usage":{"inputTokens":1000,"outputTokens":10}},"invalidSeq":null}`)
}

func TestMeasurementPreservesSynchronousReadsBeforeActivation(t *testing.T) {
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	// DSH constructs the service before its `[Service.init]` completes; Go
	// provides it only after the projections are registered, so the same
	// instance answers both reads.
	meter := NewTokenMeter(ctx)
	s, err := store.Create(ctx, "pre-activation", nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix := measurementPrefix(t, s)
	measurementAnswer(t, prefix)
	immediate, err := meter.Measure(prefix, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, ctx, Plugin{})
	ready, _ := ctx.Get(Key)
	after, err := ready.Measure(prefix, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, after, immediate)
}

func TestMeasurementRejectsCachesAndInvalidReferences(t *testing.T) {
	init := MeasurementProjectionDefinition.Init(session.SessionHeader{}, 0)
	raw := jsonOf(t, init)
	if _, err := measurementStateSchema(json.RawMessage(strings.TrimSuffix(raw, "}") + `,"surface":[]}`)); err == nil {
		t.Fatal("unknown member accepted")
	}
	if _, err := measurementStateSchema(json.RawMessage(strings.Replace(raw, `"headerSeq":null`, `"headerSeq":-1`, 1))); err == nil {
		t.Fatal("negative header reference accepted")
	}
	usage := json.RawMessage(`{"inputTokens":10,"outputTokens":2,"totalTokens":12,"cacheReadTokens":3,"cacheWriteTokens":4,"reasoningTokens":1}`)
	state := &MeasurementState{Anchor: &MeasurementAnchor{AssistantTokens: 0, Usage: usage}}
	roundTrip, err := measurementStateSchema([]byte(jsonOf(t, state)))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, jsonOf(t, roundTrip), jsonOf(t, state))
}

func TestMeasurementRebuildsAHeaderReferenceThatDoesNotMatch(t *testing.T) {
	for _, target := range []string{"current", "anchor"} {
		for _, replacement := range []string{"missing", "other", "absent"} {
			h := newHarness(t)
			s := measurementPrefix(t, h.session)
			measurementAnswer(t, s)
			mustAppend(t, s, session.EventRequestHeader, session.RequestHeaderData{
				Reason: session.HeaderChange,
				Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: "test", Model: "next"}},
			}, nil)
			checkpoint := roundTripCheckpoint(t, mustCheckpoint(t, h, s))
			expected, err := h.meter.Measure(s, nil)
			if err != nil {
				t.Fatal(err)
			}
			state, err := measurementStateSchema(checkpoint[KeyTokenMeasurement].Val)
			if err != nil {
				t.Fatal(err)
			}
			var seq *session.SessionSeq
			switch replacement {
			case "missing":
				seq = ptr(session.SessionSeq(999))
			case "other":
				if target == "current" {
					seq = state.Anchor.HeaderSeq
				} else {
					seq = state.HeaderSeq
				}
			}
			if target == "current" {
				state.HeaderSeq = seq
			} else {
				state.Anchor.HeaderSeq = seq
			}
			checkpoint[KeyTokenMeasurement] = sp.ProjectionCheckpointRow{
				Ver: 2, Seq: checkpoint[KeyTokenMeasurement].Seq, Val: []byte(jsonOf(t, state)),
			}
			if _, err := h.reg.Hydrate(s, checkpoint, nil, s.Seq()); err != nil {
				t.Fatal(err)
			}
			got, err := h.meter.Measure(s, nil)
			if err != nil {
				t.Fatal(err)
			}
			eq(t, got, expected)
			again, err := h.meter.Measure(s, nil)
			if err != nil {
				t.Fatal(err)
			}
			eq(t, again, expected)
			h.ctx.DisposeAll()
		}
	}
}

// mustCheckpoint reads the current checkpoint of the harness session.
func mustCheckpoint(t *testing.T, h *harness, s *session.Session) sp.ProjectionCheckpoint {
	t.Helper()
	checkpoint, err := h.reg.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	return checkpoint
}
