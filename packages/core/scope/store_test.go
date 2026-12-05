// Port of DSH packages/core/scope/tests/store.spec.ts.

package scope

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type testLayer struct {
	named     *NamedEntries[int]
	anonymous *AnonymousEntries[string]
}

func newTestLayer(scope ScopeKey) *testLayer {
	label := "scoped"
	if scope == nil {
		label = "global"
	}
	return &testLayer{
		named:     NewNamedEntries[int](func(name string) error { return fmt.Errorf("%s duplicate: %s", label, name) }),
		anonymous: &AnonymousEntries[string]{},
	}
}

func (l *testLayer) IsEmpty() bool { return l.named.IsEmpty() && l.anonymous.IsEmpty() }

func collect[V any](seq func(func(V) bool)) []V {
	out := []V{}
	for v := range seq {
		out = append(out, v)
	}
	return out
}

func TestNamedEntries(t *testing.T) {
	duplicate := errors.New("caller duplicate")
	var asked []string
	entries := NewNamedEntries[int](func(name string) error { asked = append(asked, name); return duplicate })
	undoA, _ := entries.Insert("a", 1)
	var live []int
	next := 0
	for v := range entries.Values() {
		live = append(live, v)
		if next == 0 {
			next++
			if _, err := entries.Insert("b", 2); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal(live, []int{1, 2}) {
		t.Fatalf("live iteration = %v", live)
	}
	if !slices.Equal(collect(entries.Keys()), []string{"a", "b"}) {
		t.Fatal("keys")
	}
	if v, ok := entries.Get("a"); !ok || v != 1 {
		t.Fatal("get")
	}
	if _, ok := entries.Get("missing"); ok || !entries.Has("b") || entries.Has("missing") || entries.IsEmpty() {
		t.Fatal("membership")
	}
	if _, err := entries.Insert("a", 3); err != duplicate || !slices.Equal(asked, []string{"a"}) {
		t.Fatalf("duplicate: %v %v", err, asked)
	}
	undoA()
	if _, err := entries.Insert("a", 3); err != nil {
		t.Fatal(err)
	}
	undoA()
	if v, _ := entries.Get("a"); v != 3 {
		t.Fatal("undo is exact and idempotent")
	}
}

func TestNamedEntriesFreshGenerationAfterDrain(t *testing.T) {
	entries := NewNamedEntries[int](nil)
	undo, _ := entries.Insert("a", 1)
	old := entries.Values()
	undo()
	if _, err := entries.Insert("b", 2); err != nil {
		t.Fatal(err)
	}
	if got := collect(old); len(got) != 0 {
		t.Fatalf("drained iterator saw %v", got)
	}
	if got := collect(entries.Values()); !slices.Equal(got, []int{2}) {
		t.Fatalf("fresh = %v", got)
	}
}

func TestAnonymousEntries(t *testing.T) {
	entries := &AnonymousEntries[string]{}
	undo1 := entries.Append("x")
	entries.Append("x")
	if got := collect(entries.Values()); !slices.Equal(got, []string{"x", "x"}) {
		t.Fatal(got)
	}
	undo1()
	undo1()
	if got := collect(entries.Values()); !slices.Equal(got, []string{"x"}) || entries.IsEmpty() {
		t.Fatal(got)
	}
}

func newLayers(t *testing.T, created *[]ScopeKey, onChange func() error) *ScopedLayers[*testLayer] {
	t.Helper()
	layers, err := NewScopedLayers(func(scope ScopeKey) (*testLayer, error) {
		if created != nil {
			*created = append(*created, scope)
		}
		return newTestLayer(scope), nil
	}, onChange)
	if err != nil {
		t.Fatal(err)
	}
	return layers
}

func pickNamed(l *testLayer) *NamedEntries[int] { return l.named }

func TestScopedLayersReadsDoNotCreate(t *testing.T) {
	var created []ScopeKey
	layers := newLayers(t, &created, nil)
	k := &key{}
	_, _ = layers.Global.named.Insert("a", 1)
	_, _ = layers.Global.named.Insert("shared", 2)
	if _, ok := layers.Peek(k); ok || len(created) != 1 {
		t.Fatal("peek created")
	}
	merged := Merge(layers, k, pickNamed)
	if !slices.Equal(merged.Names, []string{"a", "shared"}) || len(created) != 1 {
		t.Fatal(merged.Names)
	}
}

func TestScopedLayersLazyOwnershipAndReclaim(t *testing.T) {
	ctx := newRoot(t)
	k := &key{}
	scope := mustScope(t, ctx, k, nil)
	var created []ScopeKey
	layers := newLayers(t, &created, func() error { t.Fatal("notified"); return nil })
	_, _ = layers.Global.named.Insert("a", 1)
	_, _ = layers.Global.named.Insert("shared", 1)
	effect := func(action func(*testLayer) (func(), error)) *cordis.Disposer {
		d, err := layers.Effect(scope.Ctx, action, EffectOptions{Label: "test", NoNotify: true})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	removeNamed := effect(func(l *testLayer) (func(), error) { return l.named.Insert("shared", 2) })
	removeTail := effect(func(l *testLayer) (func(), error) { return l.named.Insert("c", 3) })
	removeAnon := effect(func(l *testLayer) (func(), error) { return l.anonymous.Append("kept"), nil })
	if len(created) != 2 || created[1] != k {
		t.Fatal(created)
	}
	m := Merge(layers, k, pickNamed)
	if !slices.Equal(m.Names, []string{"a", "shared", "c"}) || m.Values["shared"] != 2 {
		t.Fatal(m)
	}
	removeNamed.Dispose()
	if m := Merge(layers, k, pickNamed); m.Values["shared"] != 1 {
		t.Fatal(m)
	}
	removeTail.Dispose()
	if _, ok := layers.Peek(k); !ok {
		t.Fatal("layer reclaimed too early")
	}
	removeAnon.Dispose()
	if _, ok := layers.Peek(k); ok {
		t.Fatal("empty layer kept")
	}
}

func TestScopedLayersOrder(t *testing.T) {
	ctx := newRoot(t)
	var events []string
	layers := newLayers(t, nil, func() error { events = append(events, "notify"); return nil })
	d, err := layers.Effect(ctx, func(l *testLayer) (func(), error) {
		events = append(events, "action")
		undo, err := l.named.Insert("x", 1)
		return func() { events = append(events, "undo"); undo() }, err
	}, EffectOptions{Label: "store.order"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []string{"action", "notify"}) {
		t.Fatal(events)
	}
	d.Dispose()
	d.Dispose()
	if !slices.Equal(events, []string{"action", "notify", "undo", "notify"}) || !layers.Global.IsEmpty() {
		t.Fatal(events)
	}
}

func TestScopedLayersFailures(t *testing.T) {
	ctx := newRoot(t)
	k := &key{}
	scope := mustScope(t, ctx, k, nil)
	failFactory := true
	layers, _ := NewScopedLayers(func(s ScopeKey) (*testLayer, error) {
		if s != nil && failFactory {
			return nil, errors.New("factory failed")
		}
		return newTestLayer(s), nil
	}, nil)
	opts := EffectOptions{Label: "store", NoNotify: true}
	if _, err := layers.Effect(scope.Ctx, func(l *testLayer) (func(), error) { return l.named.Insert("never", 1) }, opts); err == nil || err.Error() != "factory failed" {
		t.Fatal(err)
	}
	failFactory = false
	if _, err := layers.Effect(scope.Ctx, func(*testLayer) (func(), error) { return nil, errors.New("action failed") }, opts); err == nil {
		t.Fatal("action error")
	}
	if _, ok := layers.Peek(k); ok {
		t.Fatal("failed action left a layer")
	}
	d, err := layers.Effect(scope.Ctx, func(l *testLayer) (func(), error) { return l.named.Insert("kept", 1) }, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layers.Effect(scope.Ctx, func(*testLayer) (func(), error) { return nil, errors.New("second") }, opts); err == nil {
		t.Fatal("second")
	}
	if l, ok := layers.Peek(k); !ok || !l.named.Has("kept") {
		t.Fatal("existing layer discarded")
	}
	d.Dispose()
}

func TestScopedLayersNotificationRollback(t *testing.T) {
	ctx := newRoot(t)
	k := &key{}
	scope := mustScope(t, ctx, k, nil)
	var events []string
	n := 0
	layers := newLayers(t, nil, func() error {
		events = append(events, "notify")
		n++
		if n == 1 {
			return errors.New("change failed")
		}
		return nil
	})
	_, err := layers.Effect(scope.Ctx, func(l *testLayer) (func(), error) {
		undo, err := l.named.Insert("rollback", 1)
		return func() { events = append(events, "undo"); undo() }, err
	}, EffectOptions{Label: "store.rollback"})
	if err == nil || err.Error() != "change failed" {
		t.Fatal(err)
	}
	if !slices.Equal(events, []string{"notify", "undo", "notify"}) {
		t.Fatal(events)
	}
	if _, ok := layers.Peek(k); ok {
		t.Fatal("layer kept")
	}
}
