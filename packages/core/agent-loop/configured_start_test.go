// Port of the DSH packages/core/agent-loop/tests/resume.spec.ts "configured
// start" rollback permutations and the scope-lifecycle.spec.ts config-create
// helper case: a create that fails after its stored session exists releases
// the write handle, and a rejecting close never displaces the primary failure.

package agentloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// logSink captures rendered log records for assertions (DSH
// `vi.spyOn(configured.logger, 'warn')`).
type logSink struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (s *logSink) Export(record cordis.LogRecord) {
	s.mu.Lock()
	s.records = append(s.records, record)
	s.mu.Unlock()
}

// warned reports whether any warn-or-worse record contains fragment.
func (s *logSink) warned(fragment string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.Level <= cordis.LogWarn && strings.Contains(record.Message, fragment) {
			return true
		}
	}
	return false
}

// captureLog installs a log sink on the root context.
func captureLog(t *testing.T, root cordis.Context) *logSink {
	t.Helper()
	sink := &logSink{}
	if _, err := root.LogExporter(sink); err != nil {
		t.Fatal(err)
	}
	return sink
}

// configuredStartEnv is a persistent harness whose loop row starts configured
// agents (DSH's `new Context()` + `plugin(AgentLoop, { agents })`).
type configuredStartEnv struct {
	*resumeEnv
	loopFiber *cordis.Fiber
	logs      *logSink
	mu        sync.Mutex
	failures  []ConfigStartFailedPayload
}

// record appends one reported startup failure (the listener runs on the loop's
// goroutine).
func (e *configuredStartEnv) record(payload ConfigStartFailedPayload) {
	e.mu.Lock()
	e.failures = append(e.failures, payload)
	e.mu.Unlock()
}

// failureCount and failureSnapshot read the reported failures safely.
func (e *configuredStartEnv) failureCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.failures)
}

func (e *configuredStartEnv) failureSnapshot() []ConfigStartFailedPayload {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]ConfigStartFailedPayload{}, e.failures...)
}

// seedStoredSession stores a balanced turn under id so a later open finds an
// artifact.
func seedBalancedSession(t *testing.T, env *resumeEnv, id string) {
	t.Helper()
	header, err := env.store.Prepare(session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Append(context.Background(), storedTurnLog(t)); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredStartValidationRollbackSwallowsARejectingClose(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	bad := -1
	badOptions := &coreagent.AgentOptions{Provider: "mock", Model: "mock", MaxTokens: &bad}
	// A rejecting close models a rollback whose durability report fails: the
	// initialization error stays primary.
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("close exploded") })

	if _, err := env.loop.Create("close-reject-config", badOptions, nil); err == nil ||
		!strings.Contains(err.Error(), "agent maxTokens must be a positive safe integer") {
		t.Fatalf("loop create err = %v", err)
	}
	if _, ok := env.agents.Get("close-reject-config"); ok {
		t.Fatal("no agent may be published")
	}

	if _, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID: "close-reject-owned", AgentOptions: badOptions,
	}); err == nil || !strings.Contains(err.Error(), "agent maxTokens must be a positive safe integer") {
		t.Fatalf("agents.create err = %v", err)
	}
	if _, ok := env.agents.Get("close-reject-owned"); ok {
		t.Fatal("no agent may be published")
	}
	// Both rollbacks reached the handle: the close failure was collected into
	// nothing, not skipped.
	if got := env.backend.closeCount(); got < 2 {
		t.Fatalf("close attempts = %d, want at least 2", got)
	}
}

func TestConfiguredStartPublishFailureSwallowsARejectingClose(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("close exploded") })
	published := 0
	if _, err := session.OnCreated(env.root, func(subject *session.Session) error {
		if subject.ID() != "config-publish-close-reject" {
			return nil
		}
		published++
		return errors.New("announce failed")
	}); err != nil {
		t.Fatal(err)
	}
	_, err := env.loop.Create("config-publish-close-reject", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err == nil || !strings.Contains(err.Error(), "announce failed") {
		t.Fatalf("create err = %v, want the publish failure", err)
	}
	if published != 1 {
		t.Fatalf("publications = %d", published)
	}
	if _, ok := env.agents.Get("config-publish-close-reject"); ok {
		t.Fatal("no agent may be published")
	}
	// The rollback closed the write handle even though that close failed.
	if got := env.backend.closeCount(); got != 1 {
		t.Fatalf("close attempts = %d, want 1", got)
	}
}

func TestConfiguredStartCreateHelperRollsBackWhenPublicationThrows(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	sessionsBefore := len(env.store.List())
	boom := true
	if _, err := session.OnCreated(env.root, func(subject *session.Session) error {
		if !boom || subject.ID() != "config-bad" {
			return nil
		}
		boom = false
		return errors.New("config publish failed")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.loop.Create("config-bad", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil); err == nil ||
		!strings.Contains(err.Error(), "config publish failed") {
		t.Fatalf("create err = %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, agentLive := env.agents.Get("config-bad")
		if !agentLive && len(env.store.List()) == sessionsBefore {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rollback left %d agents and %d sessions", len(env.agents.List()), len(env.store.List()))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestConfiguredStartFailingExactIDRestoreStaysLoud(t *testing.T) {
	env := newConfiguredStartEnv(t, []any{map[string]any{
		"id": "main", "sessionId": "config-existing-corrupt", "provider": "mock", "model": "mock",
	}}, func(base *resumeEnv) {
		seedBalancedSession(t, base, "config-existing-corrupt")
		// The artifact exists but its open fails with a non-NotFound error:
		// corruption, not first creation.
		base.backend.setHooks(func(hooks *fakePersistHooks) { hooks.openErr = errors.New("artifact corrupt") })
	})

	deadline := time.Now().Add(5 * time.Second)
	for env.failureCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("config-start-failed was never reported")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	failures := env.failureSnapshot()
	if len(failures) != 1 {
		t.Fatalf("failures = %d", len(failures))
	}
	payload := failures[0]
	if payload.SessionID != "config-existing-corrupt" {
		t.Fatalf("session id = %q", payload.SessionID)
	}
	if payload.Error == nil || payload.Error.Error() != "artifact corrupt" {
		t.Fatalf("payload error = %v", payload.Error)
	}
	if !env.logs.warned("config-driven restore") {
		t.Fatal("no config-driven restore warning was logged")
	}
	if _, ok := env.agents.Get("config-existing-corrupt"); ok {
		t.Fatal("no agent may be published over a broken artifact")
	}
	if err := env.loopFiber.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredStartSuppressesAFailureThatLandsAfterTeardown(t *testing.T) {
	release := make(chan struct{})
	openStarted := make(chan struct{})
	env := newConfiguredStartEnv(t, []any{map[string]any{
		"id": "main", "resumeSessionId": "config-late-resume-failure", "provider": "mock", "model": "mock",
	}}, func(base *resumeEnv) {
		seedBalancedSession(t, base, "config-late-resume-failure")
		base.backend.setHooks(func(hooks *fakePersistHooks) {
			hooks.openBlocks = true
			hooks.openStubborn = true
			hooks.openBlocked = openStarted
			hooks.openRelease = release
			hooks.openResultErr = errors.New("late backend failure")
		})
	})
	select {
	case <-openStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the configured resume never reached the backend")
	}
	// Ownership deactivates while the open is still pending; the failure that
	// lands afterwards has no owner to inform.
	disposed := make(chan error, 1)
	go func() { disposed <- env.loopFiber.DisposeAsync(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	for env.loop.ownership.isActive() {
		if time.Now().After(deadline) {
			t.Fatal("teardown never deactivated ownership")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if err := <-disposed; err != nil {
		t.Fatalf("loop disposal err = %v", err)
	}
	// A landing failure is not reported after teardown (DSH polls 20 ms).
	time.Sleep(20 * time.Millisecond)
	if snapshot := env.failureSnapshot(); len(snapshot) != 0 {
		t.Fatalf("failures = %+v", snapshot)
	}
	if _, ok := env.agents.Get("config-late-resume-failure"); ok {
		t.Fatal("the late handle must not publish an agent")
	}
}

// newConfiguredStartEnv mounts the harness services and the fake persistence
// backend, runs prepare, and then starts the loop row with the given
// configured agents (DSH's `new Context()` + `plugin(AgentLoop, { agents })`).
func newConfiguredStartEnv(t *testing.T, agents []any, prepare func(*resumeEnv)) *configuredStartEnv {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, newMockAdapter(chunksEntry(textResponse("configured")))); err != nil {
		t.Fatal(err)
	}
	backend := newFakePersistence()
	mount(t, root, pluginEntry{fakePersistencePlugin{backend}, nil})
	base := &resumeEnv{harness: h, t: t, backend: backend}
	if prepare != nil {
		prepare(base)
	}
	env := &configuredStartEnv{resumeEnv: base, logs: captureLog(t, root)}
	if _, err := root.On(EventConfigStartFailed, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 1 {
			if payload, ok := args[0].(ConfigStartFailedPayload); ok {
				env.record(payload)
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{
		"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.loopFiber = fiber
	if fiber.State() != cordis.Active {
		t.Fatalf("agent-loop plugin: %v (%v)", fiber.State(), fiber.Error())
	}
	env.loop, _ = cordis.Get(root, Key)
	if env.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	return env
}
