// Port of DSH packages/interaction/action-cards/tests/projection.spec.ts
// "replays v3 replacements from the log and restores a current checkpoint
// with its suffix", over the real projection registry.

package actioncards

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestReplaysStaleCheckpointsAndRestoresACurrentOneWithItsSuffix(t *testing.T) {
	w := newWorld(t, nil)
	registry, _ := cordis.Get(w.root, sessionprojection.Key)
	s := w.agent.Session()
	open := w.offer(nil, nil, 1)
	started := w.offer(nil, nil, 2)
	creating := ActionCardDecision{CardID: started, Action: testAction, Phase: "creating"}
	if err := w.cards.Record(w.agent, creating); err != nil {
		t.Fatal(err)
	}
	dismissed := w.offer(nil, nil, 3)
	dismissal := ActionCardDecision{CardID: dismissed, Action: testAction, Phase: "dismissed"}
	if err := w.cards.Record(w.agent, dismissal); err != nil {
		t.Fatal(err)
	}
	prefix, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	row := prefix[ProjectionKey]
	legacy, err := DecodeState(row.Val)
	if err != nil {
		t.Fatal(err)
	}
	legacy.View.Decisions[string(open)] = ActionCardDecision{CardID: open, Action: testAction, Phase: "replaced"}
	legacyVal, _ := json.Marshal(legacy)
	stale := maps.Clone(prefix)
	stale[ProjectionKey] = sessionprojection.ProjectionCheckpointRow{Ver: 3, Seq: row.Seq, Val: legacyVal}
	example := w.offer(map[string]any{"action": "my_example", "title": "Counter", "brief": "Keep a counter visible.", "details": map[string]any{"value": "a"}}, nil, 4)
	events := s.Events()
	restore := func(checkpoint sessionprojection.ProjectionCheckpoint, offset int) string {
		t.Helper()
		result, err := registry.Restore(checkpoint, events[offset:], session.SessionLogOffset(offset), s.Header(), s.InheritedEventCount())
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(result)
		return string(data)
	}
	full := restore(sessionprojection.ProjectionCheckpoint{}, 0)
	if floor, _ := registry.RestoreFloor(stale); floor != 0 {
		t.Fatal(floor)
	}
	if got := restore(stale, 0); got != full {
		t.Fatalf("stale:\n got %s\nwant %s", got, full)
	}
	if got := restore(prefix, row.Seq+1); got != full {
		t.Fatalf("suffix:\n got %s\nwant %s", got, full)
	}
	result, _ := registry.Restore(sessionprojection.ProjectionCheckpoint{}, events, 0, s.Header(), s.InheritedEventCount())
	recovered, err := DecodeState(result.Checkpoint[ProjectionKey].Val)
	if err != nil {
		t.Fatal(err)
	}
	ids := slices.Sorted(maps.Keys(recovered.View.Proposals))
	want := []string{string(open), string(started), string(dismissed), string(example)}
	slices.Sort(want)
	if !reflect.DeepEqual(ids, want) {
		t.Fatal(ids)
	}
	if !reflect.DeepEqual(recovered.View.Decisions, map[string]ActionCardDecision{string(started): creating, string(dismissed): dismissal}) {
		t.Fatal(recovered.View.Decisions)
	}
	if pending := slices.Sorted(maps.Keys(recovered.PendingStatus)); !reflect.DeepEqual(pending, slices.Sorted(slices.Values([]string{string(started), string(dismissed)}))) {
		t.Fatal(pending)
	}
}
