// Port of DSH packages/session-query/session-query/tests/session-query.spec.ts,
// tests/tracing.spec.ts and tests/observation.spec.ts (selected cases; see
// PARITY.md).

package sessionquery

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func eventLog(t *testing.T, text string) []session.SessionEvent {
	return ev(t, `{"type":"turn/start","seq":0,"time":10,"data":{"turn":1}}`, userMessage(1, 11, text),
		`{"type":"turn/end","seq":2,"time":12,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
}

func intp(v int) *int { return &v }

func TestReadSessionReturnsDetachedLogAndRejectsCorruptSeed(t *testing.T) {
	h := newHarness(t, true, Config{})
	valid, corrupt := header("valid-log", 2), header("corrupt-log", 1)
	events := eventLog(t, "valid")
	h.disk.put(valid, events, "r1")
	h.disk.put(corrupt, ev(t, `{"type":"turn/start","seq":1,"time":10,"data":{"turn":1}}`), "r1")
	snapshot, err := h.engine.ReadSession(valid.ID)
	if err != nil || !persistencetest.EqualEvents(snapshot.Events, events) || snapshot.Session.ID != valid.ID {
		t.Fatal(snapshot, err)
	}
	if _, err := h.engine.ReadSession(corrupt.ID); err == nil || !strings.Contains(err.Error(), "seq 1") {
		t.Fatal(err)
	}
}

func TestPrefersLiveOwnerAttachingDuringInspection(t *testing.T) {
	h := newHarness(t, true, Config{})
	shared := header("attach-during-inspect", 2)
	h.disk.put(shared, eventLog(t, "persisted"), "r1")
	h.disk.onRead = func(session.SessionID) {
		h.disk.onRead = nil
		h.live(t, string(shared.ID), 2, eventLog(t, "live"))
	}
	documents, err := h.engine.FilterEvents(shared.ID, nil)
	if err != nil || len(documents) != 1 || documents[0].Text != "live" {
		t.Fatal(documents, err)
	}
}

func TestReadsTitlesLivePreferredAndBatched(t *testing.T) {
	h := newHarness(t, true, Config{})
	first, second, shared := header("first", 1), header("second", 2), header("shared", 3)
	h.disk.put(first, ev(t, titleEvent(0, 10, "First title")), "r")
	h.disk.put(second, ev(t, titleEvent(0, 20, "Second title")), "r")
	h.disk.put(shared, ev(t, titleEvent(0, 30, "Stale durable title")), "r")
	h.live(t, "shared", 3, ev(t, titleEvent(0, 40, "Live title")))
	title, err := h.engine.ReadTitle(nil, "shared")
	if err != nil || title.Title != "Live title" {
		t.Fatal(title, err)
	}
	title, err = h.engine.ReadTitle(nil, "first")
	if err != nil || title.Title != "First title" || title.EventSeq != 0 || title.UpdatedAt != 10 {
		t.Fatal(title, err)
	}
	results, err := h.engine.ReadTitleSnapshots(context.Background(), []session.SessionID{"second", "first", "second", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	got := [][2]string{}
	for _, result := range results {
		got = append(got, [2]string{string(result.SessionID), result.Status})
	}
	if !reflect.DeepEqual(got, [][2]string{{"second", "fulfilled"}, {"first", "fulfilled"}, {"missing", "rejected"}}) {
		t.Fatal(got)
	}
	if results[0].Value.Title.Title != "Second title" || results[0].Value.Session.ID != "second" {
		t.Fatal(results[0])
	}
	mustCode(t, results[2].Reason, CodeSessionNotFound)
}

func TestTitleBatchBoundsConcurrencyAndPropagatesCancellation(t *testing.T) {
	h := newHarness(t, true, Config{PersistedReadConcurrency: intp(2)})
	ids := []session.SessionID{}
	for i := range 6 {
		id := "bounded-" + string(rune('a'+i))
		h.disk.put(header(id, int64(i)), ev(t, titleEvent(0, 1, id)), "r")
		ids = append(ids, session.SessionID(id))
	}
	var active, peak atomic.Int32
	h.disk.onRead = func(session.SessionID) {
		now := active.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		active.Add(-1)
	}
	results, err := h.engine.ReadTitleSnapshots(nil, ids)
	if err != nil || len(results) != 6 || peak.Load() > 2 {
		t.Fatal(results, err, peak.Load())
	}
	for i, result := range results {
		if result.SessionID != ids[i] || result.Value.Title.Title != string(ids[i]) {
			t.Fatal(result)
		}
	}
	cause := errors.New("stop")
	c, cancel := context.WithCancelCause(context.Background())
	h.disk.onRead = func(session.SessionID) { cancel(cause) }
	if _, err := h.engine.ReadTitleSnapshots(c, ids); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}

func TestReadEventWindowValidatesRequest(t *testing.T) {
	h := newHarness(t, false, Config{ReadWindowMax: intp(1)})
	s := h.live(t, "window", 1, ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`, userMessage(1, 2, "one"), userMessage(2, 3, "two"), userMessage(3, 4, "three")))
	result, err := h.engine.ReadEvent(nil, SessionEventReadRequest{SessionID: s.ID(), Seq: 2, Before: intp(1), After: intp(1)})
	if err != nil || result.StartSeq != 1 || result.EndSeq != 3 || result.Target.Seq != 2 || len(result.Events) != 3 {
		t.Fatal(result, err)
	}
	_, err = h.engine.ReadEvent(nil, SessionEventReadRequest{SessionID: s.ID(), Seq: 9})
	mustCode(t, err, CodeEventNotFound)
	for _, request := range []SessionEventReadRequest{{Seq: 0, Before: intp(-1)}, {Seq: 0, Before: intp(2)}} {
		request.SessionID = s.ID()
		_, err := h.engine.ReadEvent(nil, request)
		mustCode(t, err, CodeInvalidWindow)
	}
}

func TestMergesPersistenceWithLivePrecedenceAndDetectsConflicts(t *testing.T) {
	h := newHarness(t, true, Config{})
	shared, durable := header("shared", 3), header("durable", 2)
	h.disk.put(shared, eventLog(t, "persisted"), "r")
	h.disk.put(durable, eventLog(t, "durable"), "r")
	h.live(t, "shared", 3, eventLog(t, "live"))
	records, err := h.engine.ListSessions(nil)
	if err != nil {
		t.Fatal(err)
	}
	got := [][3]any{}
	for _, record := range records {
		got = append(got, [3]any{string(record.Header.ID), record.Live, record.Persisted})
	}
	if !reflect.DeepEqual(got, [][3]any{{"shared", true, true}, {"durable", false, true}}) || records[0].FormatStatus != "current" {
		t.Fatal(got)
	}
	surface, err := h.engine.ReadSurface("shared")
	if err != nil || len(surface.Events) != 1 || ExtractSessionEventText(surface.Events[0]) != "live" || *surface.CapturedThroughSeq != 3 {
		t.Fatal(surface, err)
	}
	surface, err = h.engine.ReadSurface("durable")
	if err != nil || ExtractSessionEventText(surface.Events[0]) != "durable" {
		t.Fatal(surface, err)
	}
	conflict := shared
	conflict.Cwd = "/conflict"
	h.disk.put(conflict, eventLog(t, "persisted"), "r2")
	_, err = h.engine.ListSessions(nil)
	mustCode(t, err, CodeSourceConflict)
}

func TestLiveReadsIndependentFromPersistenceHealth(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.live(t, "live", 1, eventLog(t, "available"))
	h.disk.listErr = errors.New("list unavailable")
	h.disk.readErr = errors.New("inspect unavailable")
	// The live seed adds its session/end-seed boundary.
	if records, err := h.engine.ListEvents("live"); err != nil || len(records) != 4 {
		t.Fatal(records, err)
	}
	if trace, err := h.engine.TraceEvent(context.Background(), SessionEventTraceRequest{SessionID: "live", Seq: 1}); err != nil || trace.Target.Seq != 1 {
		t.Fatal(trace, err)
	}
	_, err := h.engine.ListSessions(nil)
	mustCode(t, err, CodePersistenceFailed)
	_, err = h.engine.ListEvents("durable")
	mustCode(t, err, CodePersistenceFailed)
}

func TestWrapsPersistedCorruptionAndAbsence(t *testing.T) {
	h := newHarness(t, true, Config{})
	durable := header("durable-corrupt", 1)
	h.disk.put(durable, eventLog(t, "x"), "r")
	corruption := &persistence.SessionPersistenceCorruptionError{Message: "stored prefix failed validation"}
	h.disk.readErr = corruption
	_, err := h.engine.ReadSession(durable.ID)
	mustCode(t, err, CodeCorruptSession)
	if err.Error() != `stored session "durable-corrupt" is corrupt: stored prefix failed validation` || !errors.Is(err, corruption) {
		t.Fatal(err)
	}
	_, err = h.engine.ListEvents("absent")
	mustCode(t, err, CodeSessionNotFound)
	bare := newHarness(t, false, Config{})
	_, err = bare.engine.ListEvents("absent")
	mustCode(t, err, CodeSessionNotFound)
}

func TestInvalidDirectConfig(t *testing.T) {
	for _, config := range []Config{{ReadWindowMax: intp(-1)}, {PersistedReadConcurrency: intp(0)}, {PreparedSessionCacheSize: intp(0)}} {
		_, err := NewSessionQueryEngine(cordisRoot(t), config, nullBackend{})
		mustCode(t, err, CodeInvalidConfig)
	}
}

func TestFilterSessionsAndClassifySurfaces(t *testing.T) {
	h := newHarness(t, false, Config{})
	h.live(t, "a", 1, helperEvents(t))
	h.live(t, "b", 2, nil)
	records, err := h.engine.FilterSessions(nil, []SessionResultFilter{{Kind: "id", Values: []*string{str("a")}}})
	if err != nil || len(records) != 1 || records[0].Header.ID != "a" {
		t.Fatal(records, err)
	}
	events, err := h.engine.ListEvents("a")
	if err != nil {
		t.Fatal(err)
	}
	surfaces := []string{}
	for _, record := range events {
		surfaces = append(surfaces, record.Surface)
	}
	if !reflect.DeepEqual(surfaces, []string{"shadowed", "log-only", "current", "log-only", "log-only"}) {
		t.Fatal(surfaces)
	}
}
