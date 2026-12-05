// Port of DSH packages/core/scope/tests/scope.spec.ts.

package scope

import (
	"errors"
	"slices"
	"sort"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type key struct{ name string }

func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

func mustScope(t *testing.T, ctx cordis.Context, k ScopeKey, options *CreateScopeOptions) *Scope {
	t.Helper()
	scope, err := CreateScope(ctx, k, options)
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestCreateScopeTagsNearestWins(t *testing.T) {
	ctx := newRoot(t)
	outerKey, innerKey := &key{"outer"}, &key{"inner"}
	outer := mustScope(t, ctx, outerKey, nil)
	inner := mustScope(t, outer.Ctx, innerKey, nil)
	if ScopeOf(ctx) != nil {
		t.Fatal("root is unscoped")
	}
	if ScopeOf(outer.Ctx) != outerKey || ScopeOf(outer.Ctx.Extend()) != outerKey {
		t.Fatal("outer tag")
	}
	if ScopeOf(inner.Ctx) != innerKey {
		t.Fatal("nearest tag wins")
	}
	if err := inner.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := outer.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestScopeDisposeRunsEffectsOnce(t *testing.T) {
	ctx := newRoot(t)
	var events []string
	scope := mustScope(t, ctx, &key{"sync"}, nil)
	if _, err := scope.Ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { events = append(events, "disposed") }}
	}); err != nil {
		t.Fatal(err)
	}
	events = append(events, "registered")
	_ = scope.RawDispose()
	_ = scope.Dispose()
	_ = scope.Dispose()
	if !slices.Equal(events, []string{"registered", "disposed"}) {
		t.Fatalf("events = %v", events)
	}
}

func TestScopeTargetRoutesByKey(t *testing.T) {
	ctx := newRoot(t)
	keyA, keyB := &key{"A"}, &key{"B"}
	scopeA := mustScope(t, ctx, keyA, nil)
	scopeB := mustScope(t, ctx, keyB, nil)
	var heard []string
	listen := func(c cordis.Context, label string, options cordis.EventOptions) {
		if _, err := OnWithOptions(c, "scope-test/ping", options, func(args []cordis.Value) cordis.EventResult {
			heard = append(heard, label+args[0].(string))
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
	}
	listen(ctx, "global:", cordis.EventOptions{})
	listen(scopeA.Ctx, "A:", cordis.EventOptions{})
	listen(scopeB.Ctx, "B:", cordis.EventOptions{})
	Emit(ctx, ScopeTarget(ctx, keyA), "scope-test/ping", "a")
	Emit(ctx, ScopeTarget(ctx, keyB), "scope-test/ping", "b")
	Emit(ctx, ScopeTarget(ctx, nil), "scope-test/ping", "none")
	if want := []string{"global:a", "A:a", "global:b", "B:b", "global:none"}; !slices.Equal(heard, want) {
		t.Fatalf("heard = %v", heard)
	}

	heard = nil
	listen(scopeA.Ctx, "G:", cordis.EventOptions{Global: true})
	Emit(ctx, ScopeTarget(ctx, &key{"other"}), "scope-test/ping", "foreign")
	if want := []string{"global:foreign", "G:foreign"}; !slices.Equal(heard, want) {
		t.Fatalf("global listeners: %v", heard)
	}
}

type veto struct{ called bool }

func (v *veto) Filter(cordis.Context) bool { v.called = true; return false }

func TestScopeTargetPreservesBaseFilter(t *testing.T) {
	ctx := newRoot(t)
	k := &key{"A"}
	scope := mustScope(t, ctx, k, nil)
	var heard []string
	for _, c := range []cordis.Context{ctx, scope.Ctx} {
		if _, err := On(c, "scope-test/ping", func(args []cordis.Value) cordis.EventResult {
			heard = append(heard, args[0].(string))
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := &veto{}
	Emit(ctx, ScopeTarget(base, k), "scope-test/ping", "vetoed")
	if len(heard) != 0 || !base.called {
		t.Fatalf("heard = %v called = %v", heard, base.called)
	}
}

func TestCarrierIdentity(t *testing.T) {
	k := &key{"key"}
	subject := &key{"subject"}
	carrier := ScopeTarget(subject, k)
	if !IsScopeCarrier(carrier) || CarrierKeyOf(carrier) != k {
		t.Fatal("carrier")
	}
	if IsScopeCarrier(subject) || CarrierKeyOf(subject) != nil {
		t.Fatal("non-carrier")
	}
}

func TestScopeParentChain(t *testing.T) {
	ctx := newRoot(t)
	preset, agent := &key{"preset"}, &key{"agent"}
	mustScope(t, ctx, preset, nil)
	mustScope(t, ctx, agent, &CreateScopeOptions{Parent: preset})
	if ScopeParentOf(agent) != preset || ScopeParentOf(preset) != nil {
		t.Fatal("parents")
	}
	if chain := ScopeChainOf(agent); len(chain) != 2 || chain[0] != agent || chain[1] != preset {
		t.Fatalf("chain = %v", chain)
	}
	if len(ScopeChainOf(nil)) != 0 {
		t.Fatal("empty chain")
	}
	if _, err := BindScopeParent(preset, agent); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := BindScopeParent(preset, preset); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("self cycle: %v", err)
	}
}

func TestScopeRebindOnlyThroughBinding(t *testing.T) {
	presetA, presetB, agent := &key{"a"}, &key{"b"}, &key{"agent"}
	binding, err := BindScopeParent(agent, presetA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BindScopeParent(agent, presetB); !errors.Is(err, ErrScopeAlreadyBound) {
		t.Fatalf("rebind: %v", err)
	}
	if err := binding.Rebind(presetB); err != nil {
		t.Fatal(err)
	}
	if chain := ScopeChainOf(agent); chain[1] != presetB {
		t.Fatal("rebound")
	}
	child := &key{"child"}
	if _, err := BindScopeParent(child, agent); err != nil {
		t.Fatal(err)
	}
	if err := binding.Rebind(child); !errors.Is(err, ErrScopeCycle) {
		t.Fatalf("rebind cycle: %v", err)
	}
}

func TestAncestorTaggedListenerAdmitsDescendantDispatch(t *testing.T) {
	ctx := newRoot(t)
	preset, agent, other := &key{"preset"}, &key{"agent"}, &key{"other-preset"}
	presetScope := mustScope(t, ctx, preset, nil)
	agentScope := mustScope(t, ctx, agent, &CreateScopeOptions{Parent: preset})
	otherScope := mustScope(t, ctx, other, nil)
	var seen []string
	for label, c := range map[string]cordis.Context{"untagged": ctx, "preset": presetScope.Ctx, "agent": agentScope.Ctx, "other": otherScope.Ctx} {
		if _, err := On(c, "probe/event", func([]cordis.Value) cordis.EventResult {
			seen = append(seen, label)
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
	}
	Emit(ctx, ScopeTarget(nil, agent), "probe/event")
	sort.Strings(seen)
	if !slices.Equal(seen, []string{"agent", "preset", "untagged"}) {
		t.Fatalf("agent dispatch: %v", seen)
	}
	seen = nil
	Emit(ctx, ScopeTarget(nil, preset), "probe/event")
	sort.Strings(seen)
	if !slices.Equal(seen, []string{"preset", "untagged"}) {
		t.Fatalf("preset dispatch: %v", seen)
	}
}
