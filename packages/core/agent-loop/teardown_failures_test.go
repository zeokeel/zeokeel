// Port of the DSH packages/core/agent-loop/tests/resume.spec.ts cases whose
// subject is *when* a teardown signal settles: the collected machine-teardown
// and close failures of one disposal, a resume rejected promptly while its
// backend open is still hung (the late handle is closed afterwards), and a
// create whose abandoned backend create resolves a handle after the abort.
//
// DSH spies on `machine.scope.dispose`/`stored.close`; Go injects the machine
// failure through a failing async effect on the agent's own scope fiber, which
// is the same teardown path (`ReactLoopAgent.scope.Dispose`).

package agentloop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// disposalQuiescenceBound bounds every "settles promptly" assertion. DSH races
// its lifecycle promise against a 1000 ms setTimeout; Go allows the same
// order of magnitude twice for a loaded machine, still far below any timeout a
// hung teardown would hit. It is a hang guard — the assertion is "it settled at
// all", never "it settled in 2 s" — so the -race build scales the window it
// allows itself through disposalSettleBudget (race_enabled_test.go).
const disposalQuiescenceBound = 2 * time.Second

// disposalSettleBudget is how long a case waits for the settlement above.
func disposalSettleBudget() time.Duration { return scaledWallClock(disposalQuiescenceBound) }

func TestResumeCombinesAMachineTeardownFailureWithACloseFailure(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("hi"))))
	handle, err := env.create(t, "drain-both-fail", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := handle.Agent.(*ReactLoopAgent)
	if !ok {
		t.Fatalf("agent type = %T", handle.Agent)
	}
	// The machine's own teardown fails: a scope effect that rejects at dispose
	// (DSH `vi.spyOn(machine.scope, 'dispose')`).
	if _, err := a.Ctx().EffectAsync(func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error { return errors.New("scope exploded") }}
	}); err != nil {
		t.Fatal(err)
	}
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("close exploded") })

	failure := handle.Dispose()
	var aggregate *AggregateError
	if !errors.As(failure, &aggregate) {
		t.Fatalf("disposal err = %v, want a collected failure", failure)
	}
	if !strings.Contains(aggregate.Message, `agent "drain-both-fail" disposal failed`) {
		t.Fatalf("aggregate message = %q", aggregate.Message)
	}
	var messages []string
	for _, member := range aggregate.Errors {
		messages = append(messages, member.Error())
	}
	if len(messages) != 2 || !strings.Contains(messages[0], "scope exploded") ||
		!strings.Contains(messages[1], "close exploded") {
		t.Fatalf("collected failures = %v", messages)
	}
	// Teardown reached quiescence before the rejection: the agent is gone.
	if _, ok := env.agents.Get("drain-both-fail"); ok {
		t.Fatal("agent registered")
	}
}

func TestResumeHungOpenRejectsPromptlyAndClosesTheLateHandle(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	seedBalancedSession(t, env, "resume-loop-teardown")
	release := make(chan struct{})
	openStarted := make(chan struct{})
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		hooks.openBlocks = true
		hooks.openStubborn = true
		hooks.openBlocked = openStarted
		hooks.openRelease = release
	})
	before := env.backend.closeCount()

	resuming := make(chan error, 1)
	go func() {
		_, err := env.agents.Resume(env.root, coreagent.ResumeAgentOptions{ResumeSessionID: "resume-loop-teardown"})
		resuming <- err
	}()
	select {
	case <-openStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the open never started")
	}
	disposal := make(chan error, 1)
	go func() { disposal <- env.root.DisposeAll() }()

	// The resume rejects without waiting for the hung open.
	select {
	case err := <-resuming:
		if err == nil {
			t.Fatal("resume succeeded after teardown")
		}
	case <-time.After(disposalSettleBudget()):
		t.Fatal("the hung resume did not settle promptly")
	}
	// The handle the abandoned open finally resolves is still released.
	close(release)
	select {
	case <-disposal:
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not finish after the open settled")
	}
	deadline := time.Now().Add(5 * time.Second)
	for env.backend.closeCount() != before+1 {
		if time.Now().After(deadline) {
			t.Fatalf("late handle closes = %d, want %d", env.backend.closeCount()-before, 1)
		}
		time.Sleep(time.Millisecond)
	}
	if _, ok := env.agents.Get("resume-loop-teardown"); ok {
		t.Fatal("the late publication must not register an agent")
	}
}

func TestResumeAbortedCreateClosesTheAbandonedBackendHandle(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	release := make(chan struct{})
	createStarted := make(chan struct{})
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		hooks.createBlocks = true
		hooks.createStubborn = true
		hooks.createBlocked = createStarted
		hooks.createRelease = release
	})
	before := env.backend.closeCount()
	signal, cancel := context.WithCancelCause(context.Background())

	creating := make(chan error, 1)
	go func() {
		_, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
			SessionID: "create-abandoned-handle", Signal: signal,
		})
		creating <- err
	}()
	select {
	case <-createStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the create never started")
	}
	cancel(errors.New("caller aborted create"))
	select {
	case err := <-creating:
		if err == nil || !strings.Contains(err.Error(), "caller aborted create") {
			t.Fatalf("create err = %v", err)
		}
	case <-time.After(disposalSettleBudget()):
		t.Fatal("the aborted create did not settle promptly")
	}
	if _, ok := env.store.Get("create-abandoned-handle"); ok {
		t.Fatal("the aborted create must not publish a session")
	}
	// The abandoned backend create still resolves a real write handle later;
	// the loop closes it so ownership is not leaked. Its rejecting close is
	// swallowed — no owner is left to observe it.
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("abandoned close failed") })
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for env.backend.closeCount() != before+1 {
		if time.Now().After(deadline) {
			t.Fatalf("abandoned handle closes = %d, want %d", env.backend.closeCount()-before, 1)
		}
		time.Sleep(time.Millisecond)
	}
	// Ownership was released, so the same id can be created again.
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		*hooks = fakePersistHooks{}
	})
	recreated, err := env.create(t, "create-abandoned-handle", nil, nil)
	if err != nil {
		t.Fatalf("recreate: %v", err)
	}
	if err := recreated.Dispose(); err != nil {
		t.Fatal(err)
	}
}
