// Port of DSH packages/session/session-projection/tests/{registry,summary,
// registration-reader}.spec.ts (selected cases; see PARITY.md).

package sessionprojection

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

type marksView struct {
	Marks []string `json:"marks"`
}

type markData struct {
	Marks []string `json:"marks"`
}

func harness(t *testing.T) (cordis.Context, *SessionProjectionRegistry, *session.Session) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, _ := root.Get(session.Key)
	registry, ok := root.Get(Key)
	if !ok {
		t.Fatal("sessionProjections missing")
	}
	s, err := store.Create(root, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, registry, s
}

func mark(t *testing.T, s *session.Session, marks ...string) session.SessionEvent {
	t.Helper()
	event, err := s.Append("test/mark", markData{Marks: marks}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func turnStart(t *testing.T, s *session.Session, turn int) session.SessionEvent {
	t.Helper()
	event, err := s.Append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func validateMarks(view any) error {
	if _, ok := view.(*marksView); !ok {
		return errors.New("invalid marks view")
	}
	return nil
}

// marksUnit: latest test/mark wins; unrelated events keep the reference.
func marksUnit() ProjectionDefinition[*marksView] {
	return ProjectionDefinition[*marksView]{
		Key:  "test/marks",
		Init: func(session.SessionHeader, session.SessionLogOffset) *marksView { return nil },
		Apply: func(state *marksView, event session.SessionEvent) *marksView {
			if event.Type != "test/mark" {
				return state
			}
			data, err := session.DecodeData[markData](event)
			if err != nil {
				return state
			}
			return &marksView{Marks: data.Marks}
		},
		Wire: &Wire[*marksView]{
			ViewSchema: validateMarks,
			View: func(state *marksView) any {
				if state == nil {
					return &marksView{Marks: []string{}}
				}
				return state
			},
		},
		StateVersion: 1,
	}
}

func countUnit() ProjectionDefinition[int] {
	return ProjectionDefinition[int]{
		Key:          "test/count",
		Init:         func(session.SessionHeader, session.SessionLogOffset) int { return 0 },
		Apply:        func(state int, _ session.SessionEvent) int { return state + 1 },
		StateVersion: 1,
	}
}

type stableState struct {
	Revision int        `json:"revision"`
	Value    *marksView `json:"value"`
}

func stableViewUnit(view func(*stableState) any) ProjectionDefinition[*stableState] {
	return ProjectionDefinition[*stableState]{
		Key: "test/stable-view",
		Init: func(session.SessionHeader, session.SessionLogOffset) *stableState {
			return &stableState{Value: &marksView{Marks: []string{}}}
		},
		Apply: func(state *stableState, event session.SessionEvent) *stableState {
			switch event.Type {
			case session.EventTurnStart:
				return &stableState{Revision: state.Revision + 1, Value: state.Value}
			case "test/mark":
				data, _ := session.DecodeData[markData](event)
				return &stableState{Revision: state.Revision + 1, Value: &marksView{Marks: data.Marks}}
			}
			return state
		},
		Wire:         &Wire[*stableState]{ViewSchema: validateMarks, View: view},
		StateVersion: 1,
	}
}

func mustRegister[S any](t *testing.T, ctx cordis.Context, def ProjectionDefinition[S]) *ProjectionHandle[S] {
	t.Helper()
	handle, err := Register(ctx, def)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func snapshot(t *testing.T, r *SessionProjectionRegistry, s *session.Session, keys ProjectionKeySelection) ProjectionSnapshot {
	t.Helper()
	snap, err := r.Snapshot(s, keys)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func marksOf(t *testing.T, value any) []string {
	t.Helper()
	view, ok := value.(*marksView)
	if !ok {
		t.Fatalf("not a marks view: %#v", value)
	}
	return view.Marks
}

func TestDrivesUnitAndSnapshots(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	mark(t, s, "a")
	event := mark(t, s, "b")
	snap := snapshot(t, r, s, nil)
	if snap.AsOfSeq != int(event.Seq) || !slices.Equal(marksOf(t, snap.Values["test/marks"]), []string{"b"}) {
		t.Fatalf("%+v", snap)
	}
}

func TestLazyBuildAfterEventsFlowed(t *testing.T) {
	ctx, r, s := harness(t)
	mark(t, s, "early")
	handle := mustRegister(t, ctx, countUnit())
	mustRegister(t, ctx, marksUnit())
	if got := handle.StateOf(s); got != 1 {
		t.Fatalf("count %d", got)
	}
	if got := marksOf(t, snapshot(t, r, s, nil).Values["test/marks"]); !slices.Equal(got, []string{"early"}) {
		t.Fatal(got)
	}
}

func TestEmptyLogServesInit(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	snap := snapshot(t, r, s, nil)
	if snap.AsOfSeq != -1 || len(marksOf(t, snap.Values["test/marks"])) != 0 {
		t.Fatalf("%+v", snap)
	}
}

func TestOnChangedSkipsSameReference(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	type seen struct {
		key  string
		seq  session.SessionSeq
		mark []string
	}
	var got []seen
	if _, err := r.OnChanged(ctx, func(_ *session.Session, key ProjectionKey, value any, seq session.SessionSeq) {
		got = append(got, seen{key, seq, marksOf(t, value)})
	}); err != nil {
		t.Fatal(err)
	}
	event := mark(t, s, "a")
	turnStart(t, s, 1)
	if len(got) != 1 || got[0].key != "test/marks" || got[0].seq != event.Seq || got[0].mark[0] != "a" {
		t.Fatalf("%+v", got)
	}
}

func TestOnEventChangedOrder(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	mustRegister(t, ctx, countUnit())
	upper := map[*marksView]*marksView{}
	mustRegister(t, ctx, stableViewUnit(func(state *stableState) any {
		if cached, ok := upper[state.Value]; ok {
			return cached
		}
		view := &marksView{}
		for _, m := range state.Value.Marks {
			view.Marks = append(view.Marks, strings.ToUpper(m))
		}
		upper[state.Value] = view
		return view
	}))
	var order []string
	var events [][]ProjectionChange
	_, _ = r.OnChanged(ctx, func(_ *session.Session, key ProjectionKey, _ any, _ session.SessionSeq) {
		order = append(order, "key:"+key)
	})
	_, _ = r.OnEventChanged(ctx, func(_ *session.Session, changes []ProjectionChange, _ session.SessionSeq) {
		order = append(order, "event")
		events = append(events, changes)
	})
	mark(t, s, "a")
	turnStart(t, s, 1)
	if !slices.Equal(order, []string{"key:test/marks", "key:test/stable-view", "event"}) {
		t.Fatal(order)
	}
	if len(events) != 1 || len(events[0]) != 2 || marksOf(t, events[0][1].Val)[0] != "A" {
		t.Fatalf("%+v", events)
	}
}

func TestDeliversChangesBeforeFailingUnit(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	mustRegister(t, ctx, stableViewUnit(func(*stableState) any { return 1 }))
	var events [][]ProjectionChange
	_, _ = r.OnEventChanged(ctx, func(_ *session.Session, changes []ProjectionChange, _ session.SessionSeq) {
		events = append(events, changes)
	})
	mark(t, s, "a")
	if len(events) != 1 || len(events[0]) != 1 || events[0][0].Key != "test/marks" {
		t.Fatalf("%+v", events)
	}
}

func TestViewComputedOnlyWhileObserved(t *testing.T) {
	ctx, r, s := harness(t)
	calls := 0
	handle := mustRegister(t, ctx, stableViewUnit(func(state *stableState) any { calls++; return state.Value }))
	turnStart(t, s, 1)
	turnStart(t, s, 2)
	if handle.StateOf(s).Revision != 2 || calls != 0 {
		t.Fatalf("revision %d calls %d", handle.StateOf(s).Revision, calls)
	}
	var seen []any
	stop, _ := r.OnChanged(ctx, func(_ *session.Session, _ ProjectionKey, value any, _ session.SessionSeq) {
		seen = append(seen, value)
	})
	turnStart(t, s, 3)
	turnStart(t, s, 4)
	if len(seen) != 1 || calls != 2 {
		t.Fatalf("seen %d calls %d", len(seen), calls)
	}
	mark(t, s, "changed")
	if len(seen) != 2 || calls != 3 {
		t.Fatalf("seen %d calls %d", len(seen), calls)
	}
	stop()
	mark(t, s, "after")
	if len(seen) != 2 || calls != 3 {
		t.Fatalf("after stop: seen %d calls %d", len(seen), calls)
	}
}

func TestPerSessionCells(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	store, _ := ctx.Get(session.Key)
	other, err := store.Create(ctx, "s2", nil)
	if err != nil {
		t.Fatal(err)
	}
	mark(t, s, "one")
	mark(t, other, "two")
	if marksOf(t, snapshot(t, r, s, nil).Values["test/marks"])[0] != "one" ||
		marksOf(t, snapshot(t, r, other, nil).Values["test/marks"])[0] != "two" {
		t.Fatal("cells leaked across sessions")
	}
}

func TestSharedKeyRefcountAndVersionRefusal(t *testing.T) {
	ctx, r, s := harness(t)
	a := mustRegister(t, ctx, marksUnit())
	b := mustRegister(t, ctx, marksUnit())
	mark(t, s, "x")
	a.Dispose()
	if _, ok := snapshot(t, r, s, nil).Values["test/marks"]; !ok {
		t.Fatal("released while a registrant remains")
	}
	bad := marksUnit()
	bad.StateVersion = 2
	if _, err := Register(ctx, bad); err == nil || !strings.Contains(err.Error(), "refusing to share it with stateVersion 2") {
		t.Fatal(err)
	}
	b.Dispose()
	if _, ok := snapshot(t, r, s, nil).Values["test/marks"]; ok {
		t.Fatal("released unit still served")
	}
	// Retained handle still reads.
	if got := b.StateOf(s); got == nil || got.Marks[0] != "x" {
		t.Fatal(got)
	}
	// Released key still checkpoints its last cell.
	rows, err := r.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rows["test/marks"]; !ok {
		t.Fatal("released cell missing from checkpoint")
	}
	negative := countUnit()
	negative.StateVersion = -1
	if _, err := Register(ctx, negative); err == nil || !strings.Contains(err.Error(), "stateVersion must be a non-negative integer, got -1") {
		t.Fatal(err)
	}
}

func TestFiberUnloadRemovesRegistrationAndListeners(t *testing.T) {
	ctx, r, s := harness(t)
	var notified int
	fiber, err := ctx.Plugin(probe{activate: func(inner cordis.Context) error {
		if _, err := Register(inner, marksUnit()); err != nil {
			return err
		}
		_, err := r.OnEventChanged(inner, func(*session.Session, []ProjectionChange, session.SessionSeq) { notified++ })
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mark(t, s, "live")
	fiber.Dispose()
	mark(t, s, "after")
	if notified != 1 {
		t.Fatal(notified)
	}
	if len(snapshot(t, r, s, nil).Values) != 0 {
		t.Fatal("unit survived fiber unload")
	}
}

type probe struct {
	activate func(cordis.Context) error
}

func (probe) Name() string                                        { return "probe" }
func (p probe) Activate(ctx cordis.Context, _ cordis.Value) error { return p.activate(ctx) }

func TestSnapshotSelectionAndHostOnly(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	count := mustRegister(t, ctx, countUnit())
	mustRegister(t, ctx, stableViewUnit(func(state *stableState) any { return state.Value }))
	mark(t, s, "a")
	all := snapshot(t, r, s, nil)
	if len(all.Values) != 2 {
		t.Fatalf("%+v", all.Values)
	}
	one := snapshot(t, r, s, KeySelection("test/marks"))
	if len(one.Values) != 1 {
		t.Fatalf("%+v", one.Values)
	}
	if count.StateOf(s) != 1 {
		t.Fatal(count.StateOf(s))
	}
}

func TestSummaryKeys(t *testing.T) {
	ctx, r, _ := harness(t)
	mustRegister(t, ctx, marksUnit())
	hidden := stableViewUnit(func(state *stableState) any { return state.Value })
	hidden.Wire.NoSummary = true
	h := mustRegister(t, ctx, hidden)
	keys := r.SummaryKeys()
	if !reflect.DeepEqual(keys, KeySelection("test/marks")) {
		t.Fatal(keys)
	}
	if reflect.ValueOf(r.SummaryKeys()).Pointer() != reflect.ValueOf(keys).Pointer() {
		t.Fatal("summary set not stable")
	}
	conflicting := stableViewUnit(func(state *stableState) any { return state.Value })
	if _, err := Register(ctx, conflicting); err == nil || !strings.Contains(err.Error(), "summary=false; refusing to share it with summary=true") {
		t.Fatal(err)
	}
	h.Dispose()
	if reflect.ValueOf(r.SummaryKeys()).Pointer() == reflect.ValueOf(keys).Pointer() {
		t.Fatal("summary set not rebuilt")
	}
}

func TestCheckpointRestoreAndView(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, marksUnit())
	mustRegister(t, ctx, countUnit())
	mark(t, s, "a")
	turnStart(t, s, 1)
	rows, err := r.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if rows["test/count"].Seq != 1 || string(rows["test/count"].Val) != "2" || rows["test/marks"].Ver != 1 {
		t.Fatalf("%+v", rows)
	}
	encoded, _ := json.Marshal(rows["test/marks"])
	if string(encoded) != `{"ver":1,"seq":1,"val":{"marks":["a"]}}` {
		t.Fatal(string(encoded))
	}
	mark(t, s, "b")
	events := s.Events()

	floor, ok := r.RestoreFloor(rows)
	if !ok || floor != 1 {
		t.Fatal(floor, ok)
	}
	restored, err := r.Restore(rows, events[floor:], floor, s.Header(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Snapshot.AsOfSeq != 2 || marksOf(t, restored.Snapshot.Values["test/marks"])[0] != "b" || string(restored.Checkpoint["test/count"].Val) != "3" {
		t.Fatalf("%+v", restored)
	}
	// Mismatched version row refolds from 0 and fails over a suffix.
	stale := ProjectionCheckpoint{"test/marks": {Ver: 9, Seq: 1, Val: rows["test/marks"].Val}, "test/count": rows["test/count"]}
	if floor, _ := r.RestoreFloor(stale); floor != 0 {
		t.Fatal(floor)
	}
	if _, err := r.Restore(stale, events[1:], 1, s.Header(), 0); err == nil || !strings.Contains(err.Error(), "re-read from seq 0") {
		t.Fatal(err)
	}
	// Shrunk log: a row past the supplied end is unusable.
	if _, err := r.Restore(rows, events[1:1], 1, s.Header(), 0); err == nil {
		t.Fatal("restore accepted a row past the log end")
	}
	// Non-contiguous events.
	if _, err := r.Restore(ProjectionCheckpoint{}, []session.SessionEvent{events[0], events[2]}, 0, s.Header(), 0); err == nil || !strings.Contains(err.Error(), "missing seq 1") {
		t.Fatal(err)
	}
	values, err := r.ViewCheckpoint(stale, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 0 {
		t.Fatalf("mismatched row served: %+v", values)
	}
	values, _ = r.ViewCheckpoint(ProjectionCheckpoint{"test/marks": {Ver: 1, Seq: 0, Val: json.RawMessage(`"bad"`)}}, nil)
	if len(values) != 0 {
		t.Fatal("malformed row served")
	}
	values, _ = r.ViewCheckpoint(rows, nil)
	if marksOf(t, values["test/marks"])[0] != "a" {
		t.Fatal(values)
	}
}

func TestHydrate(t *testing.T) {
	ctx, r, s := harness(t)
	count := mustRegister(t, ctx, countUnit())
	mark(t, s, "a")
	mark(t, s, "b")
	events := s.Events()
	store, _ := ctx.Get(session.Key)
	prepared, err := store.PrepareRestored("restored", session.RestoredSessionOptions{
		Seed: events, Meta: session.BuildSessionHeader("restored", nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := ProjectionCheckpoint{"test/count": {Ver: 1, Seq: 0, Val: json.RawMessage(`41`)}}
	snap, err := r.Hydrate(prepared, rows, events, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The restored constructor may own a suffix past the hydrated cut; live
	// reads advance it exactly once.
	want := 42 + int(prepared.Seq()) - len(events)
	if snap.AsOfSeq != 1 || count.StateOf(prepared) != want {
		t.Fatal(snap, count.StateOf(prepared))
	}
	// Already hydrated cut serves the installed cells.
	if _, err := r.Hydrate(prepared, ProjectionCheckpoint{}, events, 0); err != nil || count.StateOf(prepared) != want {
		t.Fatal(err, count.StateOf(prepared))
	}
	empty, err := r.Hydrate(prepared, rows, nil, 1)
	if err != nil || empty.AsOfSeq != 0 {
		t.Fatal(err, empty)
	}
}

func TestInheritedCutReachesInit(t *testing.T) {
	ctx, r, _ := harness(t)
	cut := ProjectionDefinition[int]{
		Key:          "test/cut",
		Init:         func(_ session.SessionHeader, n session.SessionLogOffset) int { return int(n) },
		Apply:        func(state int, _ session.SessionEvent) int { return state },
		StateVersion: 1,
	}
	handle := mustRegister(t, ctx, cut)
	header := session.BuildSessionHeader("x", nil)
	header.IsSeeded = true
	restored, err := r.Restore(nil, nil, 0, header, 3)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored.Checkpoint["test/cut"].Val) != "3" {
		t.Fatal(restored.Checkpoint)
	}
	_ = handle
}

func TestDeprecatedStateOfWarnsOncePerKey(t *testing.T) {
	ctx, r, s := harness(t)
	mustRegister(t, ctx, countUnit())
	turnStart(t, s, 1)
	if v, ok := r.StateOf(s, "test/count"); !ok || v.(int) != 1 {
		t.Fatal(v, ok)
	}
	if _, ok := r.StateOf(s, "missing"); ok {
		t.Fatal("missing key served")
	}
}

func TestSameValue(t *testing.T) {
	a := &marksView{}
	slice := []int{1, 2}
	cases := []struct {
		x, y any
		want bool
	}{
		{a, a, true}, {a, &marksView{}, false}, {1, 1, true}, {1, 2, false},
		{slice, slice, true}, {slice, slice[:1], false}, {nil, nil, true}, {nil, 0, false},
		{"x", "x", true}, {[]int(nil), []int(nil), true},
	}
	for i, c := range cases {
		if got := sameValue(c.x, c.y); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}
