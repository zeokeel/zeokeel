// Port of selected DSH packages/core/agent-loop/tests/scope-lifecycle.spec.ts
// cases: the Agent scope tag, scoped dispatch isolation, concurrent-identity
// rejection, disposed-context registration, and pre-aborted creation.

package agentloop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
)

func TestScopeLifecycleTagsTheAgentContext(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "a1", nil)
	if key := scope.ScopeOf(a.Ctx()); key != coreagent.Agent(a) {
		t.Fatalf("scope key = %#v, want the agent", key)
	}
}

func TestScopeLifecycleAgentContextHearsOnlyItsOwnAgent(t *testing.T) {
	h := newHarness(t, newMockAdapter(chunksEntry(textResponse("one")), chunksEntry(textResponse("two"))), nil)
	a := h.create(t, "a", nil)
	b := h.create(t, "b", nil)
	var mu sync.Mutex
	var heard []string
	if _, err := coreagent.OnStatus(a.Ctx(), func(p coreagent.StatusPayload) error {
		mu.Lock()
		heard = append(heard, string(p.Agent.ID())+":"+string(p.Status))
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(a.Ctx(), func(p coreagent.StatusPayload) error {
		if p.Agent != coreagent.Agent(a) {
			mu.Lock()
			heard = append(heard, "b-leak:"+string(p.Agent.ID()))
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(a.Ctx(), func(_ context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, b, "for b")
	waitIdle(t, b)
	mu.Lock()
	if len(heard) != 0 {
		mu.Unlock()
		t.Fatalf("b's events leaked into a's scope: %v", heard)
	}
	mu.Unlock()
	send(t, a, "for a")
	waitIdle(t, a)
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, entry := range heard {
		if entry == "a:running" || entry == "a:idle" {
			found = true
		}
		if strings.HasPrefix(entry, "b-leak:") {
			t.Fatalf("b's events leaked into a's scope: %v", heard)
		}
	}
	if !found {
		t.Fatalf("a's own events were not heard: %v", heard)
	}
}

func TestScopeLifecycleRejectsAConcurrentSameIDCreationBeforeSetup(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	gate := make(chan struct{})
	setupStarted := make(chan struct{})
	var once sync.Once
	type result struct {
		handle *coreagent.AgentHandle
		err    error
	}
	first := make(chan result, 1)
	go func() {
		handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
			SessionID: "concurrent-enter",
			Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
				once.Do(func() { close(setupStarted) })
				<-gate
				return nil, nil
			},
		})
		first <- result{handle, err}
	}()
	select {
	case <-setupStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the first setup never started")
	}
	live, ok := h.store.Get("concurrent-enter")
	if !ok {
		t.Fatal("the prepared session must be live during setup")
	}
	secondSetupCalled := false
	if _, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "concurrent-enter",
		Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			secondSetupCalled = true
			return nil, nil
		},
	}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second create error = %v", err)
	}
	if secondSetupCalled {
		t.Fatal("the rejected creation must not start its setup")
	}
	if got := len(h.agents.List()); got != 0 {
		t.Fatalf("agents = %d", got)
	}
	if sessions := h.store.List(); len(sessions) != 1 || sessions[0] != live {
		t.Fatalf("sessions = %v", sessions)
	}
	close(gate)
	outcome := <-first
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	if outcome.handle.Agent.Session() != live {
		t.Fatal("the created agent must own the prepared session")
	}
	if err := outcome.handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(h.agents.List()) != 0 || len(h.store.List()) != 0 {
		t.Fatalf("disposal must release both registries: %d agents, %d sessions", len(h.agents.List()), len(h.store.List()))
	}
}

func TestScopeLifecycleRegistrationsThroughADisposedContextFail(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnStatus(handle.Agent.Ctx(), func(coreagent.StatusPayload) error { return nil }); err == nil {
		t.Fatal("registering through a disposed agent context must fail")
	}
}

func TestScopeLifecycleRejectsAnAlreadyAbortedCreationSignal(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	// DSH's non-Error abort reason has no Go equivalent distinct from an
	// error: a cancellation cause is the reason (PARITY deviation).
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(gaveUpError{})
	if _, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "pre-aborted", Signal: signal,
	}); err == nil || !strings.Contains(err.Error(), "caller gave up") {
		t.Fatalf("error = %v", err)
	}
	plain, cancelPlain := context.WithCancel(context.Background())
	cancelPlain()
	if _, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{SessionID: "plain-aborted", Signal: plain}); err == nil {
		t.Fatal("a plain cancellation must still be rejected")
	}
	if _, ok := h.agents.Get("pre-aborted"); ok {
		t.Fatal("no agent may be published")
	}
	if _, ok := h.store.Get("pre-aborted"); ok {
		t.Fatal("no session may stay live")
	}
	if _, ok := h.store.Get("plain-aborted"); ok {
		t.Fatal("no session may stay live")
	}
}

type gaveUpError struct{}

func (gaveUpError) Error() string { return "caller gave up" }

func TestScopeLifecycleCreationSettlesBeforeTheCallerSeesTheHandle(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	setup := false
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "serial-creation",
		Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			setup = true
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Dispose() }()
	if !setup {
		t.Fatal("creation must await the serial setup before returning the handle")
	}
	if _, live := h.agents.Get("serial-creation"); !live {
		t.Fatal("the agent must be registered when the caller receives the handle")
	}
}
