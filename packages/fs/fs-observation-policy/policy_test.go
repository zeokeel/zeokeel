// Port of DSH packages/fs/fs-observation-policy/tests/policy.spec.ts.

package fsobservationpolicy

import (
	"context"
	"runtime"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type exec struct{ session any }

func (e exec) AgentSession() any { return e.session }

func ownerExec(owner any) exec { return exec{session: owner} }

func target(path string) dshfs.FsTarget {
	return dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(path), DisplayPath: path}
}

func present(version string) dshfs.FsObservation {
	return dshfs.FsObservation{Kind: "present", Version: dshfs.FsVersion(version)}
}

var absent = dshfs.FsObservation{Kind: "absent"}

func setup(t *testing.T) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, fiber
}

func writeIntent(ctx cordis.Context, t dshfs.FsTarget, actor any) *dshfs.FsWriteIntent {
	intent, _ := dshfs.WriteIntent(context.Background(), ctx, t, actor)
	return intent
}

func editIntent(ctx cordis.Context, t dshfs.FsTarget, actor any) (*dshfs.FsVersion, error) {
	return dshfs.EditIntent(context.Background(), ctx, t, actor)
}

func expectCode(t *testing.T, err error, code, message string) {
	t.Helper()
	got, _ := dsherror.CodeOf(err)
	if got != code || (message != "" && err.Error() != message) {
		t.Fatalf("expected %s %q, got %v", code, message, err)
	}
}

func expectVersion(t *testing.T, version *dshfs.FsVersion, err error, want string) {
	t.Helper()
	if err != nil || version == nil || string(*version) != want {
		t.Fatalf("expected version %s, got %v %v", want, version, err)
	}
}

func isCreate(intent *dshfs.FsWriteIntent) bool {
	return intent != nil && intent.Kind == "createIfAbsent"
}

func TestWriteIntentDecision(t *testing.T) {
	ctx, _ := setup(t)
	if !isCreate(writeIntent(ctx, target("a.txt"), nil)) || !isCreate(writeIntent(ctx, target("a.txt"), ownerExec(&struct{}{}))) ||
		!isCreate(writeIntent(ctx, target("a.txt"), struct{}{})) || !isCreate(writeIntent(ctx, target("a.txt"), ownerExec(nil))) {
		t.Fatal("unobserved")
	}
	owner := ownerExec(&struct{ x int }{})
	dshfs.EmitObserved(ctx, target("a.txt"), present("v7"), owner)
	if intent := writeIntent(ctx, target("a.txt"), owner); intent.Kind != "replaceIfVersion" || intent.Version != "v7" {
		t.Fatal(intent)
	}
	dshfs.EmitObserved(ctx, target("b.txt"), absent, owner)
	if !isCreate(writeIntent(ctx, target("b.txt"), owner)) {
		t.Fatal("absent")
	}
}

func TestEditIntentDecision(t *testing.T) {
	ctx, _ := setup(t)
	_, err := editIntent(ctx, target("a.txt"), ownerExec(&struct{}{}))
	expectCode(t, err, "FS_NOT_OBSERVED", `edit requires reading "a.txt" first`)
	_, err = editIntent(ctx, target("a.txt"), nil)
	expectCode(t, err, "FS_NOT_OBSERVED", "")
	_, err = editIntent(ctx, target("a.txt"), ownerExec(nil))
	expectCode(t, err, "FS_NOT_OBSERVED", "")
	owner := ownerExec(&struct{ x int }{})
	dshfs.EmitObserved(ctx, target("a.txt"), present("v3"), owner)
	version, err := editIntent(ctx, target("a.txt"), owner)
	expectVersion(t, version, err, "v3")
	dshfs.EmitObserved(ctx, target("a.txt"), absent, owner)
	_, err = editIntent(ctx, target("a.txt"), owner)
	expectCode(t, err, "FS_NOT_FOUND", `cannot edit "a.txt": not found`)
	dshfs.EmitObserved(ctx, target("a.txt"), present("v2"), owner)
	version, err = editIntent(ctx, target("a.txt"), owner)
	expectVersion(t, version, err, "v2")
	// A no-owner observation records nothing.
	dshfs.EmitObserved(ctx, target("c.txt"), present("v0"), nil)
	_, err = editIntent(ctx, target("c.txt"), ownerExec(&struct{ y int }{}))
	expectCode(t, err, "FS_NOT_OBSERVED", "")
}

func TestOwnersAreIndependent(t *testing.T) {
	ctx, _ := setup(t)
	a, b := ownerExec(&struct{ a int }{}), ownerExec(&struct{ b int }{})
	dshfs.EmitObserved(ctx, target("a.txt"), present("v0"), a)
	_, err := editIntent(ctx, target("a.txt"), b)
	expectCode(t, err, "FS_NOT_OBSERVED", "")
	version, err := editIntent(ctx, target("a.txt"), a)
	expectVersion(t, version, err, "v0")
	if !isCreate(writeIntent(ctx, target("a.txt"), b)) {
		t.Fatal("b inherited a's observation")
	}
}

func TestOccupiesTheSingleDecisionSlot(t *testing.T) {
	ctx, _ := setup(t)
	secondRan := false
	if _, err := dshfs.OnWriteIntent(ctx, func(_ context.Context, _ dshfs.FsTarget, _ any, next func() (*dshfs.FsWriteIntent, error)) (*dshfs.FsWriteIntent, error) {
		secondRan = true
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dshfs.OnEditIntent(ctx, func(_ context.Context, _ dshfs.FsTarget, _ any, next func() (*dshfs.FsVersion, error)) (*dshfs.FsVersion, error) {
		secondRan = true
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	owner := ownerExec(&struct{}{})
	dshfs.EmitObserved(ctx, target("a.txt"), present("v0"), owner)
	if !isCreate(writeIntent(ctx, target("b.txt"), owner)) {
		t.Fatal("decision")
	}
	if _, err := editIntent(ctx, target("a.txt"), owner); err != nil || secondRan {
		t.Fatal(err, secondRan)
	}
}

func TestDisposalDropsStateAndListeners(t *testing.T) {
	ctx, fiber := setup(t)
	owner := ownerExec(&struct{}{})
	dshfs.EmitObserved(ctx, target("a.txt"), present("v0"), owner)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if intent := writeIntent(ctx, target("a.txt"), owner); intent != nil {
		t.Fatal(intent)
	}
	if version, err := editIntent(ctx, target("a.txt"), owner); version != nil || err != nil {
		t.Fatal(version, err)
	}
	if _, err := ctx.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := editIntent(ctx, target("a.txt"), owner)
	expectCode(t, err, "FS_NOT_OBSERVED", "")
}

func TestDeleteIntent(t *testing.T) {
	ctx, fiber := setup(t)
	actor := ownerExec(&struct{}{})
	intent := func() (*dshfs.FsVersion, error) {
		return dshfs.DeleteIntent(context.Background(), ctx, target("a"), actor)
	}
	_, err := intent()
	expectCode(t, err, "FS_NOT_OBSERVED", `delete requires reading "a" first`)
	dshfs.EmitObserved(ctx, target("a"), absent, actor)
	_, err = intent()
	expectCode(t, err, "FS_NOT_FOUND", `cannot delete "a": not found`)
	dshfs.EmitObserved(ctx, target("a"), present("v7"), actor)
	version, err := intent()
	expectVersion(t, version, err, "v7")
	_ = fiber.Dispose()
	if version, err := intent(); version != nil || err != nil {
		t.Fatal(version, err)
	}
}

func TestCollectedSessionFreesItsState(t *testing.T) {
	gate := NewObservedStateGate()
	func() {
		live := &session.Session{}
		gate.Observe(target("a"), present("v1"), ownerExec(live))
		if version, err := gate.EditIntent(target("a"), ownerExec(live)); err != nil || *version != "v1" {
			t.Fatal(version, err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		runtime.GC()
		gate.mu.Lock()
		remaining := len(gate.observed)
		gate.mu.Unlock()
		if remaining == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("session state retained after collection")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
