// Port of DSH
// packages/experimental/browser-use-runtime/tests/resources.spec.ts: session
// browser resource ownership. The DSH spec's Promise choreography becomes
// channels here (`Promise.withResolvers` → an unbuffered gate), and its
// `AbortController` becomes a `context.CancelCauseFunc`.

package browseruseruntime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// gate is `Promise.withResolvers`: open it once, wait for it many times.
type gate struct {
	once sync.Once
	done chan struct{}
	mu   sync.Mutex
	err  error
}

func newGate() *gate { return &gate{done: make(chan struct{})} }

func (g *gate) resolve() { g.once.Do(func() { close(g.done) }) }

func (g *gate) reject(err error) {
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
	g.resolve()
}

func (g *gate) wait() { <-g.done }

// waitError returns the gate's rejection.
func (g *gate) failure() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

type resourceOwner struct {
	agent      *agenttest.Stub
	fiber      *cordis.Fiber
	unregister func()
}

// dispose ends the Agent's scoped context (its owned effects) and unregisters
// it.
func (o *resourceOwner) dispose() error {
	err := o.fiber.DisposeAsync(context.Background())
	o.unregister()
	return err
}

// ownerPlugin is the empty plugin backing one Agent-scoped context.
type ownerPlugin struct{}

func (ownerPlugin) Name() string                                { return "browser-test-agent" }
func (ownerPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

type resourceFixture struct {
	ctx    cordis.Context
	agents *coreagent.AgentRegistry
}

func newResourceFixture(t *testing.T) *resourceFixture {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() {
		if err := ctx.DisposeAll(); err != nil {
			t.Logf("dispose: %v", err)
		}
	})
	if _, err := ctx.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&coreagent.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	agents, ok := cordis.Get(ctx, coreagent.Key)
	if !ok {
		t.Fatal("agents service missing")
	}
	return &resourceFixture{ctx: ctx, agents: agents}
}

// owner registers one live Agent in the registry.
func (f *resourceFixture) owner(t *testing.T, id string) *resourceOwner {
	t.Helper()
	fiber, err := f.ctx.Plugin(ownerPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := fiber.Context()
	if !ok {
		t.Fatal("agent scope has no context")
	}
	stub := agenttest.New(ownerCtx, id, "")
	unregister, err := f.agents.Register(f.ctx, stub)
	if err != nil {
		t.Fatal(err)
	}
	return &resourceOwner{agent: stub, fiber: fiber, unregister: unregister}
}

// assertBrowserError checks one BrowserSessionError's class and code.
func assertBrowserError(t *testing.T, err error, code, message string) {
	t.Helper()
	var browser *BrowserSessionError
	if !errors.As(err, &browser) {
		t.Fatalf("error %v (%T) is not a BrowserSessionError", err, err)
	}
	if browser.ErrorName() != ErrorName || browser.Code != code {
		t.Fatalf("error = %s/%s, want %s/%s", browser.ErrorName(), browser.Code, ErrorName, code)
	}
	if !strings.Contains(browser.Error(), message) {
		t.Fatalf("error %q does not contain %q", browser.Error(), message)
	}
}

func TestSessionResourcesAcquiresOnceAndSeparatesSessions(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	closed := 0
	var closeMu sync.Mutex
	opened := 0
	var openMu sync.Mutex
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[*agenttest.Stub]{
		Label: "test",
		Open: func(_ context.Context, owner agent.Agent) (*OwnedSessionResource[*agenttest.Stub], error) {
			openMu.Lock()
			opened++
			openMu.Unlock()
			stub := owner.(*agenttest.Stub)
			return &OwnedSessionResource[*agenttest.Stub]{Value: stub, Close: func(context.Context) error {
				closeMu.Lock()
				closed++
				closeMu.Unlock()
				return nil
			}}, nil
		},
	})
	first, err := resources.Get(context.Background(), a.agent)
	if err != nil {
		t.Fatal(err)
	}
	again, err := resources.Get(context.Background(), a.agent)
	if err != nil {
		t.Fatal(err)
	}
	other, err := resources.Get(context.Background(), b.agent)
	if err != nil {
		t.Fatal(err)
	}
	if first != again || other == first {
		t.Fatalf("acquisitions are not per-Session: %p %p %p", first, again, other)
	}
	if opened != 2 {
		t.Fatalf("open called %d times, want 2", opened)
	}
	// Disposing the Agent's context is the owner cleanup path.
	if err := a.dispose(); err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
	_, err = resources.Get(context.Background(), a.agent)
	assertBrowserError(t, err, CodeBrowserOwnerNotLive, "not a live browser owner")
	resumed := fixture.owner(t, "a")
	if resource, err := resources.Get(context.Background(), resumed.agent); err != nil || resource == first {
		t.Fatalf("resumed acquisition = %v, %v", resource, err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if closed != 3 {
		t.Fatalf("closed = %d, want 3", closed)
	}
	if resources.Available(b.agent) {
		t.Fatal("disposed resources report an available Session")
	}
	_, err = resources.Get(context.Background(), b.agent)
	assertBrowserError(t, err, CodeBrowserOwnerNotLive, "not a live browser owner")
}

func TestSessionResourcesReservesAttachedBrowserWhileAcquisitionOrCleanupIsPending(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	opened := newGate()
	released := newGate()
	closing := newGate()
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label:     "attached",
		Exclusive: true,
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			opened.wait()
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error {
				closing.resolve()
				released.wait()
				return nil
			}}, nil
		},
	})
	if !resources.Available(a.agent) || !resources.Available(b.agent) {
		t.Fatal("an idle attached browser is available to both Sessions")
	}
	acquiring := make(chan error, 1)
	go func() { _, err := resources.Get(context.Background(), a.agent); acquiring <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for resources.Available(b.agent) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !resources.Available(a.agent) {
		t.Fatal("the acquiring Session is not available")
	}
	if resources.Available(b.agent) {
		t.Fatal("a second Session is available while the attachment is pending")
	}
	_, err := resources.Get(context.Background(), b.agent)
	assertBrowserError(t, err, CodeBrowserLocked, "already reserved")
	opened.resolve()
	if err := <-acquiring; err != nil {
		t.Fatal(err)
	}
	disposing := make(chan struct{})
	go func() {
		defer close(disposing)
		_ = a.dispose()
	}()
	closing.wait()
	if resources.Available(a.agent) || resources.Available(b.agent) {
		t.Fatal("a closing attachment still admits Sessions")
	}
	_, err = resources.Get(context.Background(), b.agent)
	assertBrowserError(t, err, CodeBrowserLocked, "already reserved")
	released.resolve()
	<-disposing
	if !resources.Available(b.agent) {
		t.Fatal("the attachment was not released")
	}
	if _, err := resources.Get(context.Background(), b.agent); err != nil {
		t.Fatal(err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResourcesReleasesFailedAcquisition(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	attempts := 0
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
		Label:     "test",
		Exclusive: true,
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[int], error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("browser unavailable")
			}
			value := 1
			return &OwnedSessionResource[int]{Value: value, Close: func(context.Context) error { return nil }}, nil
		},
	})
	_, err := resources.Get(context.Background(), a.agent)
	if err == nil || !strings.Contains(err.Error(), "browser unavailable") {
		t.Fatalf("first acquisition = %v", err)
	}
	value, err := resources.Get(context.Background(), b.agent)
	if err != nil || value != 1 {
		t.Fatalf("second Session acquisition = %d, %v", value, err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResourcesRetriesFailedAcquisitionForTheSameOwner(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	closed := 0
	attempts := 0
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[int], error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("launch failed")
			}
			return &OwnedSessionResource[int]{Value: 1, Close: func(context.Context) error {
				closed++
				return nil
			}}, nil
		},
	})
	if _, err := resources.Get(context.Background(), a.agent); err == nil || !strings.Contains(err.Error(), "launch failed") {
		t.Fatalf("first acquisition = %v", err)
	}
	if value, err := resources.Get(context.Background(), a.agent); err != nil || value != 1 {
		t.Fatalf("retry = %d, %v", value, err)
	}
	if err := a.dispose(); err != nil {
		t.Fatal(err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
}

func TestSessionResourcesQuiescesDisposalWhenAcquisitionFailsDuringRollback(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	entered := newGate()
	failing := newGate()
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[int], error) {
			entered.resolve()
			failing.wait()
			return nil, failing.failure()
		},
	})
	acquiring := make(chan error, 1)
	go func() { _, err := resources.Get(context.Background(), a.agent); acquiring <- err }()
	entered.wait()
	disposed := make(chan error, 1)
	go func() { disposed <- resources.Dispose(context.Background()) }()
	failing.reject(errors.New("launch failed"))
	if err := <-acquiring; err == nil || !strings.Contains(err.Error(), "launch failed") {
		t.Fatalf("acquisition = %v", err)
	}
	if err := <-disposed; err != nil {
		t.Fatalf("disposal = %v", err)
	}
}

func TestSessionResourcesSerializesOneSessionAndSkipsCancelledQueuedWork(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error { return nil }}, nil
		},
	})
	entered := newGate()
	release := newGate()
	first := make(chan error, 1)
	go func() {
		_, err := resources.Run(context.Background(), a.agent, func(struct{}, context.Context) (any, error) {
			entered.resolve()
			release.wait()
			return 1, nil
		})
		first <- err
	}()
	entered.wait()
	queuedCalled := false
	queuedCtx, queuedCancel := context.WithCancelCause(context.Background())
	second := make(chan error, 1)
	go func() {
		_, err := resources.Run(queuedCtx, a.agent, func(struct{}, context.Context) (any, error) {
			queuedCalled = true
			return 2, nil
		})
		second <- err
	}()
	queuedCancel(errors.New("cancel queued"))
	if value, err := resources.Run(context.Background(), b.agent, func(struct{}, context.Context) (any, error) { return 3, nil }); err != nil || value != 3 {
		t.Fatalf("other Session = %v, %v", value, err)
	}
	release.resolve()
	if err := <-first; err != nil {
		t.Fatalf("first = %v", err)
	}
	if err := <-second; err == nil || !strings.Contains(err.Error(), "cancel queued") {
		t.Fatalf("queued = %v", err)
	}
	if queuedCalled {
		t.Fatal("a cancelled queued operation ran")
	}
	if value, err := resources.Run(context.Background(), a.agent, func(struct{}, context.Context) (any, error) { return 4, nil }); err != nil || value != 4 {
		t.Fatalf("after queue = %v, %v", value, err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResourcesCancelsOneCallerWhileAnotherRetainsTheAcquisition(t *testing.T) {
	for _, kind := range []string{"get", "run"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newResourceFixture(t)
			a := fixture.owner(t, "a")
			b := fixture.owner(t, "b")
			entered := newGate()
			release := newGate()
			closed := 0
			var acquisitionSignal context.Context
			var signalMu sync.Mutex
			resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
				Label:     "test",
				Exclusive: true,
				Open: func(c context.Context, _ agent.Agent) (*OwnedSessionResource[int], error) {
					signalMu.Lock()
					acquisitionSignal = c
					signalMu.Unlock()
					entered.resolve()
					release.wait()
					return &OwnedSessionResource[int]{Value: 1, Close: func(context.Context) error {
						closed++
						return nil
					}}, nil
				},
			})
			callerCtx, cancel := context.WithCancelCause(context.Background())
			executed := false
			canceled := make(chan error, 1)
			if kind == "get" {
				go func() { _, err := resources.Get(callerCtx, a.agent); canceled <- err }()
			} else {
				go func() {
					_, err := resources.Run(callerCtx, a.agent, func(int, context.Context) (any, error) {
						executed = true
						return 1, nil
					})
					canceled <- err
				}()
			}
			retained := make(chan int, 1)
			go func() {
				value, err := resources.Get(context.Background(), a.agent)
				if err != nil {
					retained <- -1
					return
				}
				retained <- value
			}()
			entered.wait()
			cancel(errors.New("cancel turn"))
			if err := <-canceled; err == nil || !strings.Contains(err.Error(), "cancel turn") {
				t.Fatalf("canceled caller = %v", err)
			}
			signalMu.Lock()
			acquiring := acquisitionSignal
			signalMu.Unlock()
			if acquiring == nil || context.Cause(acquiring) != nil {
				t.Fatal("the acquisition was canceled by a caller")
			}
			if resources.Available(b.agent) {
				t.Fatal("a second Session was admitted during the pending attachment")
			}
			if executed {
				t.Fatal("a canceled operation ran")
			}
			release.resolve()
			if value := <-retained; value != 1 {
				t.Fatalf("retained = %d", value)
			}
			if value, err := resources.Get(context.Background(), a.agent); err != nil || value != 1 {
				t.Fatalf("later get = %d, %v", value, err)
			}
			if err := resources.Dispose(context.Background()); err != nil {
				t.Fatal(err)
			}
			if closed != 1 {
				t.Fatalf("closed = %d, want 1", closed)
			}
		})
	}
}

func TestSessionResourcesRetainsLateInitializationFailure(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	ready := newGate()
	entered := newGate()
	attempts := 0
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
		Label:     "test",
		Exclusive: true,
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[int], error) {
			attempts++
			if attempts == 1 {
				entered.resolve()
				ready.wait()
				return nil, errors.New("late browser startup failed")
			}
			return &OwnedSessionResource[int]{Value: 1, Close: func(context.Context) error { return nil }}, nil
		},
	})
	callerCtx, cancel := context.WithCancelCause(context.Background())
	running := make(chan error, 1)
	go func() {
		_, err := resources.Run(callerCtx, a.agent, func(int, context.Context) (any, error) { return 1, nil })
		running <- err
	}()
	entered.wait()
	cancel(errors.New("cancel before waiting"))
	if err := <-running; err == nil || !strings.Contains(err.Error(), "cancel before waiting") {
		t.Fatalf("canceled = %v", err)
	}
	ready.reject(errors.New("late browser startup failed"))
	deadline := time.Now().Add(2 * time.Second)
	for !resources.Available(b.agent) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if value, err := resources.Get(context.Background(), b.agent); err != nil || value != 1 {
		t.Fatalf("successor = %d, %v", value, err)
	}
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResourcesReportsBareCancellation(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	entered := newGate()
	ready := newGate()
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[int]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[int], error) {
			entered.resolve()
			ready.wait()
			return &OwnedSessionResource[int]{Value: 1, Close: func(context.Context) error { return nil }}, nil
		},
	})
	callerCtx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() { _, err := resources.Get(callerCtx, a.agent); waiting <- err }()
	entered.wait()
	cancel()
	err := <-waiting
	var aborted *abortError
	if !errors.As(err, &aborted) || err.Error() != "browser operation canceled" || aborted.ErrorName() != "AbortError" {
		t.Fatalf("bare cancellation = %v", err)
	}
	ready.resolve()
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResourcesClosesLateAcquisitionDuringRacingDisposals(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	entered := newGate()
	release := newGate()
	closeEntered := newGate()
	closeReleased := newGate()
	closes := 0
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			entered.resolve()
			release.wait()
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error {
				closes++
				closeEntered.resolve()
				closeReleased.wait()
				return nil
			}}, nil
		},
	})
	acquiring := make(chan error, 1)
	go func() { _, err := resources.Get(context.Background(), a.agent); acquiring <- err }()
	entered.wait()
	ownerDisposal := make(chan error, 1)
	go func() { ownerDisposal <- a.dispose() }()
	providerDisposal := make(chan error, 1)
	go func() { providerDisposal <- resources.Dispose(context.Background()) }()
	// DSH's closeEntry aborts the entry before it awaits the late acquisition;
	// Go schedules the disposal goroutine separately, so give it that step.
	time.Sleep(20 * time.Millisecond)
	release.resolve()
	closeEntered.wait()
	select {
	case <-providerDisposal:
		t.Fatal("disposal finished before the owned resource closed")
	default:
	}
	closeReleased.resolve()
	if err := <-ownerDisposal; err != nil {
		t.Fatal(err)
	}
	if err := <-providerDisposal; err != nil {
		t.Fatal(err)
	}
	// The caller loses its wait to BROWSER_CLOSED or the owner's detach.
	err := <-acquiring
	if err == nil {
		t.Fatal("a closed acquisition was handed to a caller")
	}
	if closes != 1 {
		t.Fatalf("closes = %d, want 1", closes)
	}
}

func TestSessionResourcesInterruptsResourcesBeforeAwaitingTheOperation(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	stopped := newGate()
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label: "test",
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error {
				stopped.resolve()
				return nil
			}}, nil
		},
	})
	running := newGate()
	call := make(chan error, 1)
	go func() {
		_, err := resources.Run(context.Background(), a.agent, func(_ struct{}, signal context.Context) (any, error) {
			running.resolve()
			stopped.wait()
			if cause := context.Cause(signal); cause != nil {
				return nil, cancellationError(cause)
			}
			return nil, errors.New("the operation was not interrupted")
		})
		call <- err
	}()
	running.wait()
	if err := resources.Dispose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-call; err == nil {
		t.Fatal("a disposed operation succeeded")
	}
}

func TestSessionResourcesRetainsExclusiveOwnershipWhenCloseFails(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	b := fixture.owner(t, "b")
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label:     "test",
		Exclusive: true,
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error { return errors.New("close failed") }}, nil
		},
	})
	if _, err := resources.Get(context.Background(), a.agent); err != nil {
		t.Fatal(err)
	}
	if err := a.dispose(); err == nil {
		t.Fatal("a failing close did not fail the owner cleanup")
	}
	if _, err := resources.Get(context.Background(), b.agent); err == nil {
		assertBrowserError(t, err, CodeBrowserLocked, "already reserved")
	}
	err := resources.Dispose(context.Background())
	assertBrowserError(t, err, CodeBrowserCleanupFailed, "browser cleanup failed")
	_, err = resources.Get(context.Background(), b.agent)
	assertBrowserError(t, err, CodeBrowserOwnerNotLive, "not a live browser owner")
}

// warnSink adapts a function to cordis.LogExporter.
type warnSink func(record cordis.LogRecord)

// Export implements cordis.LogExporter.
func (s warnSink) Export(record cordis.LogRecord) { s(record) }

// disposedCause is the abort reason the agent loop uses when an Agent is
// disposed (`AgentCancelCause{Kind: "disposed"}`).
func disposedCause() error {
	return &agentloop.CancelError{Cause: session.AgentCancelCause{Kind: "disposed"}}
}

func TestSessionResourcesReportsEarlyDisposalCleanupFailure(t *testing.T) {
	fixture := newResourceFixture(t)
	a := fixture.owner(t, "a")
	var warnings []string
	var warningMu sync.Mutex
	if _, err := fixture.ctx.LogExporter(warnSink(func(record cordis.LogRecord) {
		if record.Level != cordis.LogWarn {
			return
		}
		warningMu.Lock()
		warnings = append(warnings, record.Message)
		warningMu.Unlock()
	})); err != nil {
		t.Fatal(err)
	}
	entered := newGate()
	stopped := newGate()
	resources := NewSessionResources(fixture.ctx, SessionResourceOptions[struct{}]{
		Label:     "early-close",
		Exclusive: true,
		Open: func(context.Context, agent.Agent) (*OwnedSessionResource[struct{}], error) {
			return &OwnedSessionResource[struct{}]{Close: func(context.Context) error {
				stopped.resolve()
				return errors.New("Close failed")
			}}, nil
		},
	})
	// A cancel cause shaped like the agent loop's, so the early-close path
	// runs (`reason.kind === 'disposed'`).
	callerCtx, cancel := context.WithCancelCause(context.Background())
	running := make(chan error, 1)
	go func() {
		_, err := resources.Run(callerCtx, a.agent, func(struct{}, context.Context) (any, error) {
			entered.resolve()
			stopped.wait()
			return nil, nil
		})
		running <- err
	}()
	entered.wait()
	// `{ kind: 'disposed' }` closes the browser immediately, before the Agent's
	// own cleanup waits for idle; the failed close is warned, not thrown.
	cancel(disposedCause())
	if err := <-running; err == nil {
		t.Fatal("a disposed operation succeeded")
	}
	// The kernel contains a failing cleanup, logs it, and completes the
	// disposal (DSH's `ctx.effect` teardown does the same).
	_ = a.dispose()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		warningMu.Lock()
		found := len(warnings) > 0
		warningMu.Unlock()
		if found {
			break
		}
		time.Sleep(time.Millisecond)
	}
	warningMu.Lock()
	joined := strings.Join(warnings, "\n")
	warningMu.Unlock()
	if !strings.Contains(joined, "cleanup during Session cancellation failed") {
		t.Fatalf("warnings = %q", joined)
	}
	err := resources.Dispose(context.Background())
	assertBrowserError(t, err, CodeBrowserCleanupFailed, "browser cleanup failed")
}
