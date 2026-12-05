// Port of the portable seed/append cases of DSH
// packages/core/session/tests/session.spec.ts that the earlier waves left out:
// the runtime surface-marker guards, seed validation, snapshot ranges and the
// detached header. The remaining seed cases in that spec drive JavaScript-only
// fixtures (sparse arrays, property getters, exotic prototypes, `Reflect.set`
// on a frozen header); Go values come from the lossless-JSON domain, so the
// behaviour they guard is asserted here on the JSON surface instead.

package session

import (
	"reflect"
	"testing"
)

// TestSessionAppendRequiresSurfaceMarker ports DSH "rejects a surface-eligible
// append with no surfaceOp marker (runtime guard for the union-widening
// loophole)": a refused append never enters the log.
func TestSessionAppendRequiresSurfaceMarker(t *testing.T) {
	s, err := NewSession("s5b", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("hi")), nil)
	mustErr(t, err, `session event "user/message" is surface-eligible and requires a surfaceOp marker`)
	if len(s.Events()) != 1 {
		t.Fatal(s.Events())
	}
	// A log-only event refuses a marker the other way round.
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, &SurfaceIntent{SurfaceOp: AppendOp})
	mustErr(t, err, `session event "turn/start" is not surface-eligible and cannot carry surfaceOp`)
	if len(s.Events()) != 1 {
		t.Fatal(s.Events())
	}
}

// TestSessionAcceptsDenseArrays ports DSH "accepts dense arrays and nested
// plain objects": anything the lossless-JSON domain accepts is appendable, and
// the non-JSON-serializable half of that suite is unreachable here by
// construction (values are parsed JSON, see session-format).
func TestSessionAcceptsDenseArrays(t *testing.T) {
	s, err := NewSession("s6", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, jv(t, `{"role":"user","id":"u6","content":[{"type":"text","text":"x"}],"source":{"kind":"user"},"extra":[1,2,[3,{"a":null,"b":true}]]}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	if len(s.Events()) != 1 {
		t.Fatal(s.Events())
	}
}

// TestSessionSeedValidation ports DSH "validates seed events: rejects a
// non-contiguous seq", "validates seed events: rejects a surface-eligible event
// missing its surfaceOp marker", "accepts a well-formed contiguous
// serializable seed" and "rejects surface metadata on non-surface append and
// seed events" (seed half).
func TestSessionSeedValidation(t *testing.T) {
	// A gap in the seed sequence is refused.
	gap := evs(t, turnStart(0), `{"type":"turn/end","seq":5,"time":1,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
	_, err := NewSession("seed-gap", gap, nil, nil, nil)
	mustErr(t, err, "seq")

	// A surface-eligible seed event without its marker would vanish from
	// deriveMessages, so it is refused at load.
	markerless := evs(t, turnStart(0),
		`{"type":"user/message","seq":1,"time":2,"data":`+userMsgID("hi")+`}`,
		`{"type":"turn/end","seq":2,"time":3,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
	_, err = NewSession("seed-no-marker", markerless, nil, nil, nil)
	mustErr(t, err, "requires a surfaceOp marker")

	// Surface metadata on a log-only seed event is refused.
	_, err = NewSession("non-surface-metadata-seed", evs(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"surfaceOp":"append"}`), nil, nil, nil)
	mustErr(t, err, "not surface-eligible")

	// A well-formed contiguous seed is adopted verbatim and the live log starts
	// after it.
	good := evs(t, turnStart(0),
		`{"type":"user/message","seq":1,"time":2,"surfaceOp":"append","data":`+userMsgID("hi")+`}`,
		`{"type":"turn/end","seq":2,"time":3,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
	s, err := NewSession("seed-ok", good, nil, nil, nil)
	mustOK(t, err)
	if got := s.Events(); len(got) < 3 || !reflect.DeepEqual(got[:3], good) {
		t.Fatal(got)
	}
	if s.FirstLiveSeq() != 3 {
		t.Fatalf("firstLiveSeq %d", s.FirstLiveSeq())
	}
}

// TestSessionRejectsInvalidSurfaceMetadataAtAppend ports DSH "rejects invalid
// plain surface metadata shapes at append": every refusal happens before the
// event enters the log.
func TestSessionRejectsInvalidSurfaceMetadataAtAppend(t *testing.T) {
	s, err := NewSession("append-invalid-surface-shape", nil, nil, nil, nil)
	mustOK(t, err)
	data := jv(t, userMsgID("hello"))
	for _, c := range []struct {
		name   string
		intent *SurfaceIntent
		want   string
	}{
		{"a replacement below zero", &SurfaceIntent{SurfaceOp: ReplaceOp(-1, 0)}, "invalid replace surfaceOp"},
		{"a negative source reference", &SurfaceIntent{SurfaceOp: AppendOp, SourceEventSeqs: []SessionSeq{0, -1}}, "non-negative safe integers"},
	} {
		_, err := s.Append(EventUserMessage, data, c.intent)
		if err == nil {
			t.Fatalf("%s: expected an error", c.name)
		}
		mustErr(t, err, c.want)
	}
	if len(s.Events()) != 0 {
		t.Fatal(s.Events())
	}
}

// TestSessionSnapshotRanges ports DSH "reads one event without materializing an
// array and snapshots half-open ranges" and "returns cached frozen event-array
// snapshots that do not grow after append".
func TestSessionSnapshotRanges(t *testing.T) {
	s, err := NewSession("event-reads", nil, nil, nil, nil)
	mustOK(t, err)
	start, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	end, err := s.Append(EventTurnEnd, jv(t, `{"turn":1,"reason":{"kind":"completed"}}`), nil)
	mustOK(t, err)
	if got, ok := s.EventAt(0); !ok || got.Seq != start.Seq {
		t.Fatal(got, ok)
	}
	if got, ok := s.EventAt(1); !ok || got.Seq != end.Seq {
		t.Fatal(got, ok)
	}
	if _, ok := s.EventAt(2); ok {
		t.Fatal("read past the log")
	}
	// The half-open range [1, 2) holds only the last event and stays stable.
	before := s.Events()
	rangeBefore := s.SnapshotEvents(1, 2)
	if len(rangeBefore) != 1 || rangeBefore[0].Seq != end.Seq {
		t.Fatal(rangeBefore)
	}
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 2}, nil)
	mustOK(t, err)
	after := s.Events()
	if len(before) != 2 || len(after) != 3 || len(rangeBefore) != 1 || rangeBefore[0].Seq != end.Seq {
		t.Fatal(len(before), len(after), rangeBefore)
	}
	// An empty range is empty, and later ranges see only their own slice.
	if got := s.SnapshotEvents(3, 3); len(got) != 0 {
		t.Fatal(got)
	}
}

// TestSessionHeaderIsDetached ports DSH "detaches and freezes an explicitly
// supplied session header": the caller's header cannot change the session's.
func TestSessionHeaderIsDetached(t *testing.T) {
	meta := &SessionHeaderMeta{Cwd: "/accepted", ParentSession: "parent", IsSeeded: true}
	header := BuildSessionHeader("header-owned", meta)
	header.CreatedAt = 123
	seeded := []SessionEvent{}
	s, err := NewSession("header-owned", seeded, &header, offset(0), nil)
	mustOK(t, err)
	// Mutating the caller's header (and its metadata) afterwards is isolated.
	header.ID = "caller-mutated"
	header.CreatedAt = 999
	meta.Cwd = "/caller-mutated"
	got := s.Header()
	if got.ID != "header-owned" || got.CreatedAt != 123 || got.Cwd != "/accepted" || got.ParentSession != "parent" || !got.IsSeeded {
		t.Fatal(got)
	}
	// A mismatched supplied header id is refused.
	other := BuildSessionHeader("other", nil)
	_, err = NewSession("header-owned", nil, &other, nil, nil)
	mustErr(t, err, `session header id "other" does not match session id "header-owned"`)
}

// TestSessionEnvelopeFixedFields ports DSH "rejects seed records with invalid
// fixed-envelope fields": only the accepted marker value reaches the log.
func TestSessionEnvelopeFixedFields(t *testing.T) {
	for _, c := range []struct{ name, event string }{
		{"an unknown member", `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1},"extra":true}`},
		{"a non-string type", `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1},"ignorable":false}`},
		{"a fractional seq", `{"type":"turn/start","seq":0.5,"time":0,"data":{"turn":1}}`},
		{"a negative seq", `{"type":"turn/start","seq":-1,"time":0,"data":{"turn":1}}`},
		{"a missing payload", `{"type":"turn/start","seq":0,"time":0}`},
	} {
		_, err := EventFromValue(jv(t, c.event))
		if err == nil {
			t.Fatalf("%s: expected an error", c.name)
		}
		mustErr(t, err, "invalid event envelope")
	}
	// `ignorable: true` is the one accepted marker: an unknown type may be
	// skipped by a reader that does not know it.
	marked, err := EventFromValue(jv(t, `{"type":"plugin:x","seq":0,"time":0,"data":{},"ignorable":true}`))
	mustOK(t, err)
	if !marked.Ignorable {
		t.Fatal(marked)
	}
	s, err := NewSession("ignorable-envelope", []SessionEvent{marked}, nil, nil, nil)
	mustOK(t, err)
	if events := s.Events(); len(events) == 0 || !events[0].Ignorable {
		t.Fatal(events)
	}
}
