// Port of DSH packages/core/agent/tests/agent-initiator.spec.ts. Cases about
// JavaScript Promise identity, branded/cross-realm Promises and @@species
// have no Go counterpart (operations are blocking calls; see PARITY.md).

package agent_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func initiatorHarness(t *testing.T) (cordis.Context, *agent.AgentRegistry, *cordis.Fiber) {
	t.Helper()
	ctx := root(t)
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	fiber := must(ctx.Plugin(&agent.Plugin{}, nil))
	registry, _ := cordis.Get(ctx, agent.Key)
	return ctx, registry, fiber
}

func promptly(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("initiator teardown did not settle promptly")
	}
}

func TestReportsAnAbsentInitiatorAndRequiresAnActiveBoundary(t *testing.T) {
	_, registry, _ := initiatorHarness(t)
	if got, err := registry.CurrentInitiator(context.Background()); got != nil || err != nil {
		t.Fatal(got, err)
	}
	_, err := registry.RequireInitiator(context.Background())
	wantErr(t, err, "no initiating agent is active")
}

func TestPreservesResultsAndTheInitiatorAcrossTheOperation(t *testing.T) {
	ctx, registry, _ := initiatorHarness(t)
	initiator := stub(ctx, "identity")
	value, err := agent.RunWithInitiator(registry, context.Background(), initiator, func(c context.Context) (string, error) {
		got, err := registry.RequireInitiator(c)
		if err != nil || got != agent.Agent(initiator) {
			t.Fatal(got, err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if got, _ := registry.RequireInitiator(c); got != agent.Agent(initiator) {
				t.Error("continuation lost the initiator")
			}
		}()
		<-done
		return "result", nil
	})
	if value != "result" || err != nil {
		t.Fatal(value, err)
	}
	if got, _ := registry.CurrentInitiator(context.Background()); got != nil {
		t.Fatal("leaked")
	}
}

func TestIsolatesOverlappingInitiators(t *testing.T) {
	ctx, registry, _ := initiatorHarness(t)
	a, b := stub(ctx, "a"), stub(ctx, "b")
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	errs := make(chan error, 2)
	run := func(initiator agent.Agent) {
		errs <- registry.WithInitiator(context.Background(), initiator, func(c context.Context) error {
			if got, _ := registry.RequireInitiator(c); got != initiator {
				return errors.New("wrong initiator at start")
			}
			started <- struct{}{}
			<-release
			if got, _ := registry.RequireInitiator(c); got != initiator {
				return errors.New("wrong initiator after release")
			}
			return nil
		})
	}
	go run(a)
	go run(b)
	<-started
	<-started
	if got, _ := registry.CurrentInitiator(context.Background()); got != nil {
		t.Fatal("ambient initiator")
	}
	close(release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoresNestedAndExplicitlyClearedBoundaries(t *testing.T) {
	ctx, registry, _ := initiatorHarness(t)
	parent, child := stub(ctx, "parent"), stub(ctx, "child")
	err := registry.WithInitiator(context.Background(), parent, func(c context.Context) error {
		if got, _ := registry.RequireInitiator(c); got != agent.Agent(parent) {
			return errors.New("parent")
		}
		if err := registry.WithInitiator(c, child, func(c context.Context) error {
			if got, _ := registry.RequireInitiator(c); got != agent.Agent(child) {
				return errors.New("child")
			}
			return nil
		}); err != nil {
			return err
		}
		if got, _ := registry.RequireInitiator(c); got != agent.Agent(parent) {
			return errors.New("parent restored")
		}
		return registry.WithoutInitiator(c, func(c context.Context) error {
			if got, _ := registry.CurrentInitiator(c); got != nil {
				return errors.New("cleared")
			}
			_, err := registry.RequireInitiator(c)
			if err == nil || err.Error() != "no initiating agent is active" {
				return errors.New("require inside a cleared boundary")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestoresTheParentAfterFailures(t *testing.T) {
	ctx, registry, _ := initiatorHarness(t)
	parent, child := stub(ctx, "parent"), stub(ctx, "child")
	failure := errors.New("sync failure")
	err := registry.WithInitiator(context.Background(), parent, func(c context.Context) error {
		if err := registry.WithInitiator(c, child, func(context.Context) error { return failure }); err != failure {
			return errors.New("failure not preserved")
		}
		func() {
			defer func() { _ = recover() }()
			_ = registry.WithInitiator(c, child, func(context.Context) error { panic("boom") })
		}()
		if got, _ := registry.RequireInitiator(c); got != agent.Agent(parent) {
			return errors.New("parent lost")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStopsNewBoundariesDrainsActiveOnesAndInvalidatesRetainedReferences(t *testing.T) {
	ctx, registry, fiber := initiatorHarness(t)
	initiator := stub(ctx, "draining")
	entered := make(chan struct{})
	release := make(chan struct{})
	pending := make(chan error, 1)
	go func() {
		pending <- registry.WithInitiator(context.Background(), initiator, func(c context.Context) error {
			close(entered)
			<-release
			_, err := registry.RequireInitiator(c)
			return err
		})
	}()
	<-entered
	disposed := make(chan struct{})
	go func() { _ = fiber.Dispose(); close(disposed) }()
	// Wait until the teardown closed the scope.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := registry.WithInitiator(context.Background(), initiator, func(context.Context) error { return nil })
		if err != nil {
			wantErr(t, err, "agent initiator scope is disposed")
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scope never closed")
		}
		time.Sleep(time.Millisecond)
	}
	wantErr(t, registry.WithoutInitiator(context.Background(), func(context.Context) error { return nil }), "agent initiator scope is disposed")
	select {
	case <-disposed:
		t.Fatal("disposal did not wait for the active boundary")
	default:
	}
	close(release)
	if err := <-pending; err != nil {
		t.Fatal(err)
	}
	promptly(t, disposed)
	_, err := registry.CurrentInitiator(context.Background())
	wantErr(t, err, "agent initiator scope is disposed")
	_, err = registry.RequireInitiator(context.Background())
	wantErr(t, err, "agent initiator scope is disposed")
}

func TestDoesNotSelfDeadlockWhenABoundaryDisposesTheService(t *testing.T) {
	_, registry, fiber := initiatorHarness(t)
	initiator := stub(cordis.Root(), "service-disposer")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = registry.WithInitiator(context.Background(), initiator, func(context.Context) error { return fiber.Dispose() })
	}()
	promptly(t, done)
	_, err := registry.CurrentInitiator(context.Background())
	wantErr(t, err, "agent initiator scope is disposed")
}

func TestDoesNotSelfDeadlockWhenNestedBoundariesDisposeAnAncestor(t *testing.T) {
	ctx, registry, _ := initiatorHarness(t)
	parent, child := stub(ctx, "parent-disposer"), stub(ctx, "child-disposer")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = registry.WithInitiator(context.Background(), parent, func(c context.Context) error {
			return registry.WithInitiator(c, child, func(context.Context) error { return ctx.DisposeAll() })
		})
	}()
	promptly(t, done)
	_, err := registry.CurrentInitiator(context.Background())
	wantErr(t, err, "agent initiator scope is disposed")
}

func TestExcludesTheTeardownInitiatorWhileDrainingUnrelatedBoundaries(t *testing.T) {
	ctx, registry, fiber := initiatorHarness(t)
	initiator, unrelated := stub(ctx, "async-disposer"), stub(ctx, "unrelated")
	entered := make(chan struct{})
	release := make(chan struct{})
	pending := make(chan error, 1)
	go func() {
		pending <- registry.WithInitiator(context.Background(), unrelated, func(c context.Context) error {
			close(entered)
			<-release
			got, err := registry.RequireInitiator(c)
			if err == nil && got != agent.Agent(unrelated) {
				err = errors.New("wrong initiator")
			}
			return err
		})
	}()
	<-entered
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		_ = registry.WithInitiator(context.Background(), initiator, func(context.Context) error { return fiber.Dispose() })
	}()
	select {
	case <-returned:
		t.Fatal("teardown finished before the unrelated boundary drained")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-pending; err != nil {
		t.Fatal(err)
	}
	promptly(t, returned)
	_, err := registry.CurrentInitiator(context.Background())
	wantErr(t, err, "agent initiator scope is disposed")
}
