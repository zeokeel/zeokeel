// Port of DSH packages/core/tool-registry-ptc/tests/ptc-calls.spec.ts.

package toolregistryptc

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// capturePlugin hands its activation context to the test.
type capturePlugin struct {
	name   string
	inject []string
	ctx    cordis.Context
	apply  func(ctx cordis.Context) error
}

func (p *capturePlugin) Name() string     { return p.name }
func (p *capturePlugin) Inject() []string { return p.inject }
func (p *capturePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.ctx = ctx
	if p.apply != nil {
		return p.apply(ctx)
	}
	return nil
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("plugin did not activate")
		}
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type callsFixture struct {
	root    cordis.Context
	fiber   *cordis.Fiber
	session *session.Session
	store   *session.SessionStore
	calls   *PtcCalls
	mode    func() sandbox.SandboxMode
}

func setupCalls(t *testing.T) *callsFixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "workspace-write"})
	store, _ := cordis.Get(root, session.Key)
	s, err := store.Create(root, "ptc-calls", nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := &capturePlugin{name: "ptc-calls-owner"}
	fiber := mount(t, root, owner, nil)
	calls, err := NewPtcCalls(owner.ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := cordis.Get(root, sandboxpolicy.Key)
	mode := func() sandbox.SandboxMode {
		resolved, err := policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: s})
		if err != nil {
			t.Error(err)
		}
		return resolved.Mode
	}
	return &callsFixture{root: root, fiber: fiber, session: s, store: store, calls: calls, mode: mode}
}

// async runs fn in a goroutine; the channel yields its error.
func async(fn func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	return done
}

func await(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
		return nil
	}
}

func noMode() sandbox.SandboxMode { return "" }

func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func notYet(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("settled early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestPtcCallsCommitsPolicyCancelsAndWaitsForCleanup(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	admitted := make(chan context.Context, 1)
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(current context.Context) error {
			admitted <- current
			<-cleanup
			return nil
		})
	})
	oldSignal := <-admitted
	if _, err := f.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	another, _ := f.store.Create(f.root, "another", nil)
	_ = sandboxpolicy.SetSandboxMode(another, sandbox.ModeReadOnly)
	_ = sandboxpolicy.SetSandboxMode(f.session, sandbox.ModeWorkspaceWrite)
	if oldSignal.Err() != nil {
		t.Fatal("same mode canceled the call")
	}
	_ = sandboxpolicy.SetSandboxMode(f.session, sandbox.ModeReadOnly)
	if f.mode() != sandbox.ModeReadOnly || oldSignal.Err() == nil {
		t.Fatal("mode change did not cancel")
	}
	var seen atomic.Value
	called := atomic.Bool{}
	second := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error {
			called.Store(true)
			seen.Store(f.mode())
			return nil
		})
	})
	notYet(t, second)
	if called.Load() {
		t.Fatal("successor admitted before cleanup")
	}
	_ = sandboxpolicy.SetSandboxMode(f.session, sandbox.ModeDangerFullAccess)
	close(cleanup)
	if err := await(t, first); err != nil {
		t.Fatal(err)
	}
	if err := await(t, second); err != nil || seen.Load() != sandbox.ModeDangerFullAccess {
		t.Fatal(err, seen.Load())
	}
}

func TestPtcCallsReleasesFailedCallsAndOverlapsSamePolicy(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	started := make(chan struct{})
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { close(started); <-cleanup; return nil })
	})
	<-started
	if err := f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { return errors.New("failed call") }); err == nil || err.Error() != "failed call" {
		t.Fatal(err)
	}
	if err := f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	close(cleanup)
	_ = await(t, first)
}

func TestPtcCallsHonorsCancellationWhileWaiting(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	started := make(chan struct{})
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { close(started); <-cleanup; return nil })
	})
	<-started
	_ = sandboxpolicy.SetSandboxMode(f.session, sandbox.ModeReadOnly)
	caller, cancel := context.WithCancelCause(context.Background())
	called := atomic.Bool{}
	second := async(func() error {
		return f.calls.Run(f.session.ID(), caller, f.mode, func(context.Context) error { called.Store(true); return nil })
	})
	notYet(t, second)
	cancel(errors.New("caller canceled"))
	close(cleanup)
	_ = await(t, first)
	if err := await(t, second); err == nil || err.Error() != "caller canceled" || called.Load() {
		t.Fatal(err)
	}
}

func TestPtcCallsUnloadsOnlyAfterCallsStop(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	stopped := make(chan struct{})
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(current context.Context) error {
			<-current.Done()
			close(stopped)
			<-cleanup
			return nil
		})
	})
	eventually(t, func() bool { f.calls.mu.Lock(); defer f.calls.mu.Unlock(); return len(f.calls.calls) == 1 })
	disposed := async(func() error { return f.fiber.Dispose() })
	<-stopped
	next := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { return nil })
	})
	notYet(t, disposed)
	close(cleanup)
	_ = await(t, first)
	if err := await(t, next); err == nil || !strings.Contains(err.Error(), "PTC tool registry disposed") {
		t.Fatal(err)
	}
	_ = await(t, disposed)
	err := f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { return nil })
	var failed *CodeRunFailedError
	if !errors.As(err, &failed) || failed.Name != "CodeRunFailedError" || failed.Code != CODE_RUN_UNAVAILABLE {
		t.Fatal(err)
	}
}

func TestPtcCallsResetsWhileACallIsStuck(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	admitted := make(chan context.Context, 1)
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), noMode, func(current context.Context) error {
			admitted <- current
			<-cleanup
			return nil
		})
	})
	active := <-admitted
	releaseStarted := make(chan struct{})
	released := make(chan struct{})
	var releases, notices atomic.Int32
	release := func() error { releases.Add(1); close(releaseStarted); <-released; return nil }
	reset := f.calls.Reset(f.session.ID(), release, func() error { notices.Add(1); return nil })
	nextCalled := atomic.Bool{}
	next := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), noMode, func(context.Context) error {
			if notices.Load() != 1 {
				return errors.New("notice not queued first")
			}
			nextCalled.Store(true)
			return nil
		})
	})
	if active.Err() == nil {
		t.Fatal("reset did not cancel the active call")
	}
	if f.calls.Reset(f.session.ID(), release, nil) != reset {
		t.Fatal("concurrent reset not shared")
	}
	<-releaseStarted
	if err := f.calls.Run("unrelated", context.Background(), noMode, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	close(released)
	notYet(t, next)
	if notices.Load() != 0 {
		t.Fatal("notice before call cleanup")
	}
	close(cleanup)
	if err := reset.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := await(t, next); err != nil || !nextCalled.Load() {
		t.Fatal(err)
	}
	_ = await(t, first)
	if releases.Load() != 1 {
		t.Fatal(releases.Load())
	}
}

func TestPtcCallsRefusesCodeAfterFailedReleaseUntilRetry(t *testing.T) {
	f := setupCalls(t)
	cleanup := make(chan struct{})
	started := make(chan struct{})
	first := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { close(started); <-cleanup; return nil })
	})
	<-started
	releaseFailed := make(chan struct{})
	reset := f.calls.Reset(f.session.ID(), func() error { close(releaseFailed); return errors.New("release failed") }, nil)
	called := atomic.Bool{}
	body := func(context.Context) error { called.Store(true); return nil }
	next := async(func() error { return f.calls.Run(f.session.ID(), context.Background(), f.mode, body) })
	<-releaseFailed
	notYet(t, next)
	close(cleanup)
	_ = await(t, first)
	if err := reset.Wait(); err == nil || err.Error() != "release failed" {
		t.Fatal(err)
	}
	if err := await(t, next); err == nil || !strings.Contains(err.Error(), "release failed") {
		t.Fatal(err)
	}
	err := f.calls.Run(f.session.ID(), context.Background(), f.mode, body)
	var failed *CodeRunFailedError
	if !errors.As(err, &failed) || !strings.Contains(err.Error(), "Ask the host to reset it before running more code") || called.Load() {
		t.Fatal(err)
	}
	if err := f.calls.Reset(f.session.ID(), func() error { return nil }, nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := f.calls.Run(f.session.ID(), context.Background(), f.mode, body); err != nil || !called.Load() {
		t.Fatal(err)
	}
}

func TestPtcCallsKeepsAdmissionBlockedWhenNoticeFails(t *testing.T) {
	f := setupCalls(t)
	if err := f.calls.Reset(f.session.ID(), func() error { return nil }, func() error { return errors.New("notice failed") }).Wait(); err == nil || err.Error() != "notice failed" {
		t.Fatal(err)
	}
	called := atomic.Bool{}
	body := func(context.Context) error { called.Store(true); return nil }
	if err := f.calls.Run(f.session.ID(), context.Background(), f.mode, body); err == nil || !strings.Contains(err.Error(), "Ask the host to reset it before running more code") {
		t.Fatal(err)
	}
	_ = f.calls.Reset(f.session.ID(), func() error { return nil }, nil).Wait()
	if err := f.calls.Run(f.session.ID(), context.Background(), f.mode, body); err != nil || !called.Load() {
		t.Fatal(err)
	}
}

func TestPtcCallsWaitsForIdleResetDuringDisposal(t *testing.T) {
	f := setupCalls(t)
	release := make(chan struct{})
	started := make(chan struct{})
	reset := f.calls.Reset(f.session.ID(), func() error { close(started); <-release; return nil }, nil)
	<-started
	disposedSignal := make(chan struct{})
	active := async(func() error {
		return f.calls.Run("disposal-observer", context.Background(), noMode, func(signal context.Context) error {
			<-signal.Done()
			close(disposedSignal)
			return nil
		})
	})
	eventually(t, func() bool { f.calls.mu.Lock(); defer f.calls.mu.Unlock(); return len(f.calls.calls) == 1 })
	disposed := async(func() error { return f.fiber.Dispose() })
	<-disposedSignal
	if err := f.calls.Reset(f.session.ID(), func() error { return nil }, nil).Wait(); err == nil || !strings.Contains(err.Error(), "PTC tool registry disposed") {
		t.Fatal(err)
	}
	notYet(t, disposed)
	close(release)
	_ = reset.Wait()
	_ = await(t, active)
	_ = await(t, disposed)
}

func TestPtcCallsWaitsForExternallyCanceledCalls(t *testing.T) {
	f := setupCalls(t)
	caller, cancel := context.WithCancelCause(context.Background())
	cleanup := make(chan struct{})
	started := make(chan struct{})
	first := async(func() error {
		return f.calls.Run(f.session.ID(), caller, f.mode, func(context.Context) error { close(started); <-cleanup; return nil })
	})
	<-started
	cancel(errors.New("caller canceled"))
	called := atomic.Bool{}
	second := async(func() error {
		return f.calls.Run(f.session.ID(), context.Background(), f.mode, func(context.Context) error { called.Store(true); return nil })
	})
	notYet(t, second)
	if called.Load() {
		t.Fatal("admitted early")
	}
	close(cleanup)
	_ = await(t, first)
	if err := await(t, second); err != nil || !called.Load() {
		t.Fatal(err)
	}
}
