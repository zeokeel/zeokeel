// Port of DSH packages/session-query/session-query/tests/observation.spec.ts
// (selected cases; see PARITY.md).

package sessionquery

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestLiveObservationLeasesAndFixedCut(t *testing.T) {
	h := newHarness(t, false, Config{})
	s := h.live(t, "live", 1, eventLog(t, "one"))
	observation, err := h.engine.ObserveSession("live", SessionObservationOptions{})
	if err != nil || observation.Source != ObservationLive || observation.Cursor != 3 || observation.Projections == nil {
		t.Fatal(observation, err)
	}
	if _, ok := observation.Projections.Values["sessionListMetadata"]; !ok {
		t.Fatal(observation.Projections.Values)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 2}, nil); err != nil {
		t.Fatal(err)
	}
	if len(observation.Events()) != 4 {
		t.Fatal(len(observation.Events()))
	}
	retained, err := observation.Retain()
	if err != nil || len(retained.Events()) != 4 {
		t.Fatal(err)
	}
	observation.Dispose()
	if _, err := observation.Retain(); err == nil {
		t.Fatal("retain after dispose")
	}
	none, _ := h.engine.ObserveSession("live", SessionObservationOptions{ProjectionMode: ProjectionModeNone})
	if none.Projections != nil {
		t.Fatal(none.Projections)
	}
	_, err = h.engine.ObserveSession("missing", SessionObservationOptions{})
	mustCode(t, err, CodeSessionNotFound)
}

func TestColdObservationBalancesInterruptedTurnAndCachesRevision(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("cold", 1), ev(t, `{"type":"turn/start","seq":0,"time":10,"data":{"turn":1}}`, userMessage(1, 11, "hi")), "rev-1")
	observation, err := h.engine.ObserveSession("cold", SessionObservationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	events := observation.Events()
	if observation.Source != ObservationPrepared || *observation.PersistedEventCount != 2 || len(events) != 3 ||
		events[2].Type != session.EventTurnEnd || observation.Revision != "rev-1" || observation.Cursor != 2 || observation.Projections == nil {
		t.Fatal(observation, events)
	}
	if _, live := h.store.Get("cold"); live {
		t.Fatal("prepared session must not enter the store")
	}
	again, _ := h.engine.ObserveSession("cold", SessionObservationOptions{})
	if h.disk.reads != 1 || again.Events()[0].Seq != 0 {
		t.Fatal(h.disk.reads)
	}
	h.disk.put(header("cold", 1), eventLog(t, "changed"), "rev-2")
	changed, _ := h.engine.ObserveSession("cold", SessionObservationOptions{})
	if h.disk.reads != 2 || changed.Revision != "rev-2" || len(changed.Events()) != 3 {
		t.Fatal(h.disk.reads, changed.Revision)
	}
	h.disk.put(header("empty", 1), nil, "r")
	empty, _ := h.engine.ObserveSession("empty", SessionObservationOptions{})
	if empty.Cursor != -1 {
		t.Fatal(empty.Cursor)
	}
}

func TestPreparedCacheEvictsLeastRecentlyUsedUnpinned(t *testing.T) {
	h := newHarness(t, true, Config{PreparedSessionCacheSize: intp(2)})
	for _, id := range []string{"a", "b", "c"} {
		h.disk.put(header(id, 1), eventLog(t, id), "r")
	}
	observe := func(id string) *SessionObservation {
		observation, err := h.engine.ObserveSession(session.SessionID(id), SessionObservationOptions{ProjectionMode: ProjectionModeNone})
		if err != nil {
			t.Fatal(err)
		}
		return observation
	}
	a := observe("a")
	observe("b").Dispose()
	observe("c").Dispose()
	// "a" is pinned, so "b" (least recently used unpinned) goes.
	if got := h.engine.observations.cachedIDs(); !reflect.DeepEqual(got, []session.SessionID{"a", "c"}) {
		t.Fatal(got)
	}
	observe("b").Dispose()
	if got := h.engine.observations.cachedIDs(); !reflect.DeepEqual(got, []session.SessionID{"a", "b"}) {
		t.Fatal(got)
	}
	a.Dispose()
	observe("c").Dispose()
	if got := h.engine.observations.cachedIDs(); !reflect.DeepEqual(got, []session.SessionID{"b", "c"}) {
		t.Fatal(got)
	}
}

func TestColdObservationFailures(t *testing.T) {
	h := newHarness(t, true, Config{})
	_, err := h.engine.ObserveSession("absent", SessionObservationOptions{})
	mustCode(t, err, CodeSessionNotFound)
	h.disk.put(header("bad", 1), ev(t, `{"type":"turn/start","seq":1,"time":10,"data":{"turn":1}}`), "r")
	_, err = h.engine.ObserveSession("bad", SessionObservationOptions{})
	mustCode(t, err, CodeCorruptSession)
	h.disk.put(header("boom", 1), nil, "r")
	h.disk.readErr = errors.New("disk on fire")
	_, err = h.engine.ObserveSession("boom", SessionObservationOptions{})
	mustCode(t, err, CodePersistenceFailed)
	c, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = h.engine.ObserveSession("boom", SessionObservationOptions{Signal: c})
	mustCode(t, err, CodeAborted)
}
