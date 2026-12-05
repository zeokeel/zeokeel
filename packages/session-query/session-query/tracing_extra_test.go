// Backfilled cases of DSH
// packages/session-query/session-query/tests/tracing.spec.ts: detached trace
// arrays, target-existence ordering, and the surface contract.

package sessionquery

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestTraceEventReturnsDetachedArrays(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("detached", 1), ev(t,
		userMessage(0, 1, "a"),
		userMessage(1, 2, "b"),
		`{"type":"user/message","seq":2,"time":3,"data":{"id":"u2","role":"user","content":[{"type":"text","text":"summary"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1]}`,
	), "r")
	first, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "detached", Seq: 2})
	if err != nil {
		t.Fatal(err)
	}
	first.Target.Time = -1
	first.ReplacementChain = append(first.ReplacementChain, 99)
	first.ReplacedEventSeqs = append(first.ReplacedEventSeqs, 99)
	first.SourceEventSeqs = append(first.SourceEventSeqs, 99)
	first.DerivedEventSeqs = append(first.DerivedEventSeqs, 99)
	repeated, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "detached", Seq: 2})
	if err != nil {
		t.Fatal(err)
	}
	if repeated.Target.Time == -1 ||
		!reflect.DeepEqual(repeated.ReplacedEventSeqs, []session.SessionSeq{0, 1}) ||
		!reflect.DeepEqual(repeated.SourceEventSeqs, []session.SessionSeq{0, 1}) ||
		len(repeated.ReplacementChain) != 0 || len(repeated.DerivedEventSeqs) != 0 {
		t.Fatalf("%+v", repeated)
	}
}

func TestTraceEventChecksTargetExistenceBeforeSurfaceAnalysis(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("bad-target", 1), ev(t,
		userMessage(0, 1, "a"),
		`{"type":"assistant/message","seq":1,"time":2,"data":{"stream":[],"turn":1,"step":1,"message":{"id":"a1","role":"assistant","content":[],"source":{"kind":"model","provider":"mock","model":"mock"}}},"surfaceOp":{"op":"replace","startSeq":9,"endSeq":9}}`,
	), "r")
	_, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "bad-target", Seq: 9})
	mustCode(t, err, CodeEventNotFound)
	_, err = h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "bad-target", Seq: 0})
	mustCode(t, err, CodeInvalidSurface)
}

func TestRejectsSurfaceOpOnANonSurfaceEvent(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("invalid-non-surface-op", 1), ev(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"surfaceOp":"append"}`,
	), "r")
	_, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "invalid-non-surface-op", Seq: 0})
	mustCode(t, err, CodeInvalidSurface)
}

func TestListEventsAppliesTheSameSurfaceContract(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("list-regression", 1), ev(t,
		userMessage(0, 1, "a"),
		`{"type":"user/message","seq":1,"time":2,"data":{"id":"u1","role":"user","content":[{"type":"text","text":"b"}],"source":{"kind":"user"}},"surfaceOp":"append","sourceEventSeqs":[0,0]}`,
	), "r")
	_, err := h.engine.ListEvents("list-regression")
	mustCode(t, err, CodeInvalidSurface)
}

func TestRejectsInvalidSurfaceLogs(t *testing.T) {
	cases := map[string]string{
		"non-surface sources":         `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1},"sourceEventSeqs":[0]}`,
		"empty sources":               `{"type":"user/message","seq":0,"time":1,"data":{"id":"u0","role":"user","content":[{"type":"text","text":"a"}],"source":{"kind":"user"}},"surfaceOp":"append","sourceEventSeqs":[]}`,
		"missing earlier source":      "",
		"replacement without sources": "",
	}
	for name, line := range cases {
		if line == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			h.disk.put(header("invalid-surface", 1), ev(t, line), "r")
			_, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "invalid-surface", Seq: 0})
			mustCode(t, err, CodeInvalidSurface)
		})
	}
	for name, lines := range map[string][]string{
		"missing earlier source":      {userMessage(0, 1, "a"), `{"type":"user/message","seq":1,"time":2,"data":{"id":"u1","role":"user","content":[{"type":"text","text":"b"}],"source":{"kind":"user"}},"surfaceOp":"append","sourceEventSeqs":[-1]}`},
		"replacement without sources": {userMessage(0, 1, "a"), `{"type":"user/message","seq":1,"time":2,"data":{"id":"u1","role":"user","content":[{"type":"text","text":"b"}],"source":{"kind":"user"}},"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0}}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			h.disk.put(header("invalid-surface", 1), ev(t, lines...), "r")
			_, err := h.engine.TraceEvent(nil, SessionEventTraceRequest{SessionID: "invalid-surface", Seq: 0})
			mustCode(t, err, CodeInvalidSurface)
		})
	}
}
