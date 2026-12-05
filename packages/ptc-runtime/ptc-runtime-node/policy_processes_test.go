// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/policy-processes.spec.ts:
// Node PTC processes are invalidated when a Session's committed file policy
// changes, cleanup starts immediately, and admission waits for it.

package ptcruntimenode

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type policyFixture struct {
	root      cordis.Context
	store     *session.SessionStore
	session   *session.Session
	processes *PolicyProcesses
	service   *sandboxpolicy.SandboxPolicyService
	workspace string
}

func setupPolicyProcesses(t *testing.T, mode string) *policyFixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mustPlugin(t, root, &sandboxpolicy.Plugin{}, map[string]any{"mode": mode})
	store, err := cordis.Require(root, session.Key)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := store.Create(root, "policy-processes", nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := cordis.Require(root, sandboxpolicy.Key)
	if err != nil {
		t.Fatal(err)
	}
	processes, err := NewPolicyProcesses(root)
	if err != nil {
		t.Fatal(err)
	}
	_, workspace := tempWorkspace(t)
	return &policyFixture{root: root, store: store, session: sess, processes: processes, service: service, workspace: workspace}
}

func (f *policyFixture) policy(t *testing.T) sandbox.SandboxExecutionPolicy {
	t.Helper()
	policy, err := f.service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: f.session})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func (f *policyFixture) setMode(t *testing.T, sess *session.Session, mode sandbox.SandboxMode) {
	t.Helper()
	if err := sandboxpolicy.SetSandboxMode(sess, mode); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyCleanupStartsWithoutAnotherExecution(t *testing.T) {
	f := setupPolicyProcesses(t, sandbox.ModeWorkspaceWrite)
	cleanup := make(chan struct{})
	called := make(chan struct{}, 4)
	var once sync.Once
	release := func(context.Context) error {
		called <- struct{}{}
		<-cleanup
		return nil
	}
	f.processes.Register(f.policy(t), release)
	defer once.Do(func() { close(cleanup) })
	if _, err := f.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	unrelated, err := f.store.Create(f.root, "unrelated", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.setMode(t, unrelated, sandbox.ModeReadOnly)
	f.setMode(t, f.session, sandbox.ModeWorkspaceWrite)
	select {
	case <-called:
		t.Fatal("an unchanged mode must not release the process")
	case <-time.After(100 * time.Millisecond):
	}
	f.setMode(t, f.session, sandbox.ModeReadOnly)
	<-called
	if got, _ := f.service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: f.session}); got.Mode != sandbox.ModeReadOnly {
		t.Fatalf("resolved mode %q", got.Mode)
	}
	admitted := make(chan error, 1)
	go func() { admitted <- f.processes.Wait(string(f.session.ID())) }()
	select {
	case err := <-admitted:
		t.Fatalf("admitted before cleanup settled: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	f.setMode(t, f.session, sandbox.ModeDangerFullAccess)
	once.Do(func() { close(cleanup) })
	if err := <-admitted; err != nil {
		t.Fatal(err)
	}
	// The release is retained: later admission does not run it again.
	if err := f.processes.Wait(string(f.session.ID())); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
		t.Fatal("release ran twice")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestPolicyCleanupUsesTheStandingPolicyForEscalations(t *testing.T) {
	f := setupPolicyProcesses(t, sandbox.ModeWorkspaceWrite)
	policy := f.policy(t)
	escalated := policy
	escalated.Mode = sandbox.ModeDangerFullAccess
	var mu sync.Mutex
	releases := 0
	detach := f.processes.Register(escalated, func(context.Context) error {
		mu.Lock()
		releases++
		mu.Unlock()
		return nil
	})
	f.setMode(t, f.session, sandbox.ModeWorkspaceWrite)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if releases != 0 {
		t.Fatal("the standing mode did not change")
	}
	mu.Unlock()
	// Detached and Session-less resources are not tracked (DSH detaches the
	// escalated registration before the later standing change).
	detach()
	f.processes.Register(sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: policy.WorkspaceRoot}, func(context.Context) error {
		mu.Lock()
		releases++
		mu.Unlock()
		return nil
	})()
	f.setMode(t, f.session, sandbox.ModeReadOnly)
	if err := f.processes.Wait(""); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if releases != 0 {
		t.Fatalf("released %d times", releases)
	}
}

func TestPolicyCleanupRetriesFailuresBeforeAdmission(t *testing.T) {
	f := setupPolicyProcesses(t, sandbox.ModeWorkspaceWrite)
	failure := errors.New("process observation failed")
	var mu sync.Mutex
	attempts := 0
	failing := true
	register := f.processes.Register(f.policy(t), func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if failing {
			return failure
		}
		return nil
	})
	defer register()
	f.setMode(t, f.session, sandbox.ModeReadOnly)
	// The committed-mode event starts cleanup on its own goroutine; wait for
	// that first attempt so the assertion does not race its completion.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		mu.Lock()
		started := attempts > 0
		mu.Unlock()
		if started {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := f.processes.Wait(string(f.session.ID())); !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	// The committed policy is not reverted by a failed cleanup.
	if got, _ := f.service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: f.session}); got.Mode != sandbox.ModeReadOnly {
		t.Fatalf("resolved mode %q", got.Mode)
	}
	// The invalidation path logs the failure from its own goroutine.
	found := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !found; {
		for _, record := range f.root.Logger().Service().Records() {
			if strings.Contains(record.Message, failure.Error()) {
				found = true
			}
		}
		if !found {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if !found {
		t.Fatal("the failed cleanup is logged")
	}
	// A failed cleanup stays retryable: the next admission succeeds.
	mu.Lock()
	failing = false
	mu.Unlock()
	if err := f.processes.Wait(string(f.session.ID())); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 {
		t.Fatalf("attempts %d", attempts)
	}
}

func TestPolicyCleanupWaitsForProcessesOnUnload(t *testing.T) {
	f := setupPolicyProcesses(t, sandbox.ModeWorkspaceWrite)
	cleanup := make(chan struct{})
	entered := make(chan struct{})
	f.processes.Register(sandbox.SandboxExecutionPolicy{SessionID: "unpublished", Mode: sandbox.ModeReadOnly, WorkspaceRoot: f.workspace},
		func(context.Context) error {
			close(entered)
			<-cleanup
			return nil
		})
	disposed := make(chan error, 1)
	go func() { disposed <- f.root.DisposeAll() }()
	<-entered
	close(cleanup)
	if err := <-disposed; err != nil {
		t.Fatal(err)
	}
	// The Session store is gone with the owner: appending cannot succeed.
	if err := sandboxpolicy.SetSandboxMode(f.session, sandbox.ModeReadOnly); err == nil {
		t.Fatal("the policy observer outlived its owner")
	}
}

func TestPolicyCleanupCleansExplicitResourceWithoutSessionStore(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	processes, err := NewPolicyProcesses(root)
	if err != nil {
		t.Fatal(err)
	}
	_, workspace := tempWorkspace(t)
	release := make(chan error, 1)
	processes.Register(sandbox.SandboxExecutionPolicy{SessionID: "external", Mode: sandbox.ModeReadOnly, WorkspaceRoot: workspace},
		func(context.Context) error {
			release <- nil
			return nil
		})
	if err := root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-release:
	case <-time.After(5 * time.Second):
		t.Fatal("release did not run on unload")
	}
}
