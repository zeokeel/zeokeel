// Port of DSH packages/core/agent-loop/tests/config-session-id.spec.ts (14 of
// the 17 `it` cases; the two string-coercion-observer cases and the
// effect-label nesting case are JS-runtime specific — see PARITY.md). Each test
// names the spec case it translates.

package agentloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

// configEnv is the configured-start harness: the fake persistence backend, the
// loop mounted with configured agents, captured startup failures and logs.
type configEnv struct {
	*resumeEnv
	loopFiber *cordis.Fiber
	logs      *logSink
	mu        sync.Mutex
	failures  []ConfigStartFailedPayload
}

func (e *configEnv) record(payload ConfigStartFailedPayload) {
	e.mu.Lock()
	e.failures = append(e.failures, payload)
	e.mu.Unlock()
}

func (e *configEnv) failureCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.failures)
}

func newConfigEnv(t *testing.T, adapter *mockAdapter, agents []any, prepare func(*resumeEnv)) *configEnv {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	if adapter != nil {
		if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
			t.Fatal(err)
		}
	}
	backend := newFakePersistence()
	mount(t, root, pluginEntry{fakePersistencePlugin{backend}, nil})
	base := &resumeEnv{harness: h, t: t, backend: backend}
	if prepare != nil {
		prepare(base)
	}
	env := &configEnv{resumeEnv: base, logs: captureLog(t, root)}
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
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("agent-loop plugin: %v", err)
	}
	env.loop, _ = cordis.Get(root, Key)
	if env.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	return env
}

// newConfigEnvSharing mounts the loop over an existing backend so a later run
// can resume what an earlier run persisted.
func newConfigEnvSharing(t *testing.T, backend *fakePersistence, adapter *mockAdapter, agents []any) *configEnv {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	if adapter != nil {
		if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
			t.Fatal(err)
		}
	}
	mount(t, root, pluginEntry{fakePersistencePlugin{backend}, nil})
	base := &resumeEnv{harness: h, t: t, backend: backend}
	env := &configEnv{resumeEnv: base, logs: captureLog(t, root)}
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
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatalf("agent-loop plugin: %v", err)
	}
	env.loop, _ = cordis.Get(root, Key)
	if env.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	return env
}

// mountConfiguredLoop mounts the loop over the env's core services without a
// running loop row (the configured-start tests that need their own config).
func (e *configEnv) mountConfiguredLoop(t *testing.T, agents []any) error {
	t.Helper()
	if err := e.loopFiber.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
	fiber, err := e.root.Plugin(&Plugin{}, map[string]any{
		"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	})
	if err == nil {
		e.loopFiber = fiber
		err = fiber.AwaitSettled()
		if err == nil {
			e.loop, _ = cordis.Get(e.root, Key)
		}
	}
	return err
}

// remountLoop disposes the current loop fiber and mounts a new one with the
// same config (DSH `ctx.plugin(AgentLoop, config)` after `loop.dispose()`).
func (e *configEnv) remountLoop(t *testing.T, agents []any, disposeFirst bool) *cordis.Fiber {
	t.Helper()
	if disposeFirst {
		if err := e.loopFiber.DisposeAsync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	fiber, err := e.root.Plugin(&Plugin{}, map[string]any{
		"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.loopFiber = fiber
	return fiber
}

// waitAgent polls until the agent is registered (configured startup is async).
func waitAgent(t *testing.T, env *configEnv, id string) agent.Agent {
	t.Helper()
	var found agent.Agent
	waitFor(t, "agent "+id, func() bool {
		found, _ = env.agents.Get(session.SessionID(id))
		return found != nil
	})
	return found
}

// "applies launcher identities by configured id without changing unmatched
// entries".
func TestConfigSessionIDAppliesLauncherIdentities(t *testing.T) {
	var identitiesErr error
	env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("ok"))), []any{
		map[string]any{"id": "fresh", "sessionId": "config-fresh", "model": "mock"},
		map[string]any{"id": "resumed", "sessionId": "config-resumed", "model": "mock"},
		map[string]any{"id": "unchanged", "sessionId": "config-unchanged", "model": "mock"},
	}, func(base *resumeEnv) {
		// The launcher runs before the loop row mounts.
		_, identitiesErr = cordis.Provide(base.root, ConfiguredAgentIdentitiesKey, ConfiguredAgentIdentities{
			"fresh":   {ID: "launcher-fresh"},
			"resumed": {ID: "launcher-resumed", Resume: true},
		})
	})
	if identitiesErr != nil {
		t.Fatal(identitiesErr)
	}
	fresh := waitAgent(t, env, "launcher-fresh")
	if fresh.ID() != "launcher-fresh" {
		t.Fatalf("fresh id %s", fresh.ID())
	}
	if resumed, ok := env.agents.Get("launcher-resumed"); ok {
		t.Fatalf("a resume identity must not start fresh: %+v", resumed.ID())
	}
	if resumed, ok := env.agents.Get("config-resumed"); ok {
		t.Fatalf("the overridden identity must not start: %+v", resumed.ID())
	}
	unchanged := waitAgent(t, env, "config-unchanged")
	if unchanged.ID() != "config-unchanged" {
		t.Fatalf("unchanged id %s", unchanged.ID())
	}
}

// "rejects an empty exact id before publishing an agent".
func TestConfigSessionIDRejectsAnEmptyExactID(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountHarnessServices(t, root, nil)
	fiber, err := root.Plugin(&Plugin{}, map[string]any{
		"agents": []any{map[string]any{"id": "main", "sessionId": "", "model": "mock"}},
	})
	if err == nil {
		err = fiber.AwaitSettled()
	}
	if err == nil || !strings.Contains(err.Error(), "invalid config") {
		t.Fatalf("empty exact id: %v", err)
	}
	if registry, _ := cordis.Get(root, agent.Key); registry != nil {
		if found, ok := registry.Get(""); ok {
			t.Fatalf("published %s", found.ID())
		}
	}
}

// "accepts one exact fresh id and rejects it alongside a resume id".
func TestConfigSessionIDAcceptsOneExactFreshIDAndRejectsAResumeConflict(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("ok"))),
		[]any{map[string]any{"id": "main", "sessionId": "config-exact", "model": "mock"}}, nil)
	if a := waitAgent(t, env, "config-exact"); a.ID() != "config-exact" {
		t.Fatalf("id %s", a.ID())
	}

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountHarnessServices(t, root, nil)
	fiber, err := root.Plugin(&Plugin{}, map[string]any{
		"agents": []any{map[string]any{"id": "main", "sessionId": "fresh", "resumeSessionId": "persisted", "model": "mock"}},
	})
	if err == nil {
		err = fiber.AwaitSettled()
	}
	if err == nil || !strings.Contains(err.Error(), "sessionId and resumeSessionId are mutually exclusive") {
		t.Fatalf("conflict: %v", err)
	}
}

// "rejects duplicate exact ids before asynchronous configured startup".
func TestConfigSessionIDRejectsDuplicateExactIDs(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountHarnessServices(t, root, nil)
	fiber, err := root.Plugin(&Plugin{}, map[string]any{
		"agents": []any{
			map[string]any{"id": "first", "sessionId": "shared", "model": "mock"},
			map[string]any{"id": "second", "sessionId": "shared", "model": "mock"},
		},
	})
	if err == nil {
		err = fiber.AwaitSettled()
	}
	want := `agents "first" and "second" use duplicate exact session identity "shared"`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("duplicate: %v", err)
	}
	if a, ok := root.Get(agent.Key); ok && a != nil {
		if registry, _ := cordis.Get(root, agent.Key); registry != nil {
			if found, ok := registry.Get("shared"); ok {
				t.Fatalf("published %s", found.ID())
			}
		}
	}
}

// "restores a materialized exact id across an AgentLoop-only reload".
func TestConfigSessionIDRestoresAMaterializedExactIDAcrossAReload(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("first")), chunksEntry(textResponse("second"))),
		[]any{map[string]any{"id": "main", "sessionId": "config-exact-reload", "provider": "mock", "model": "mock"}}, nil)
	first := waitAgent(t, env, "config-exact-reload")
	send(t, first, "remember me")
	waitIdle(t, first)

	env.remountLoop(t, []any{map[string]any{"id": "main", "sessionId": "config-exact-reload", "provider": "mock", "model": "mock"}}, true)
	second := waitAgent(t, env, "config-exact-reload")
	if second == first {
		t.Fatal("the reload must publish a fresh agent")
	}
	messages, err := second.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(requestTextOfMessages(messages), "remember me") {
		t.Fatalf("derived history lost the prior turn")
	}
	send(t, second, "continue")
	waitIdle(t, second)
	if got := countEvent(second.Session(), session.EventTurnStart); got != 2 {
		t.Fatalf("turn/start %d", got)
	}
}

// requestTextOfMessages joins the text blocks of a derived history.
func requestTextOfMessages(messages []llm.Message) string {
	var b strings.Builder
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				b.WriteString(block.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// "contains a configured fresh-create failure without persistence".
func TestConfigSessionIDContainsAFreshCreateFailure(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(), nil, nil)
	// A relative cwd fails session preparation inside the plain create path.
	if err := env.mountConfiguredLoop(t, []any{map[string]any{"id": "main", "model": "mock", "cwd": "relative"}}); err != nil {
		t.Fatalf("plugin mount: %v", err)
	}
	waitFor(t, "the reported failure", func() bool { return env.failureCount() == 1 })
	env.mu.Lock()
	failure := env.failures[0]
	env.mu.Unlock()
	if failure.Error == nil || !strings.Contains(failure.Error.Error(), "absolute") {
		t.Fatalf("failure %+v", failure.Error)
	}
	if !env.logs.warned("config-driven restore") {
		t.Fatal("a warning must be logged")
	}
	if got := len(env.agents.List()); got != 0 {
		t.Fatalf("agents %d", got)
	}
}

// "contains an exact-id persistence open failure".
func TestConfigSessionIDContainsAnOpenFailure(t *testing.T) {
	failure := errors.New("persistence index failed")
	env := newConfigEnv(t, newMockAdapter(), nil, func(base *resumeEnv) {
		base.backend.setHooks(func(hooks *fakePersistHooks) { hooks.openErr = failure })
	})
	if err := env.mountConfiguredLoop(t, []any{map[string]any{"id": "main", "sessionId": "config-exact-failure", "model": "mock"}}); err != nil {
		t.Fatalf("mount: %v", err)
	}

	waitFor(t, "the reported failure", func() bool { return env.failureCount() == 1 })
	env.mu.Lock()
	reported := env.failures[0]
	env.mu.Unlock()
	if reported.SessionID != "config-exact-failure" || reported.Error != failure {
		t.Fatalf("reported %+v", reported)
	}
	if !env.logs.warned(`config-driven restore of "config-exact-failure" failed: persistence index failed`) {
		t.Fatal("the restore failure must be logged")
	}
	if _, ok := env.agents.Get("config-exact-failure"); ok {
		t.Fatal("no agent may be published")
	}
}

// "abandons an exact-id open that later resolves when AgentLoop disposal
// starts" (it.each resolve/reject).
func TestConfigSessionIDAbandonsAnOpenThatSettlesAfterDisposal(t *testing.T) {
	for _, outcome := range []string{"resolve", "reject"} {
		t.Run(outcome, func(t *testing.T) {
			openBlocked := make(chan struct{})
			openRelease := make(chan struct{})
			env := newConfigEnv(t, newMockAdapter(), nil, func(base *resumeEnv) {
				base.backend.setHooks(func(hooks *fakePersistHooks) {
					hooks.openBlocks = true
					hooks.openStubborn = true
					hooks.openBlocked = openBlocked
					hooks.openRelease = openRelease
					if outcome == "reject" {
						hooks.openResultErr = errors.New("startup cancelled by teardown")
					}
				})
			})
			if err := env.mountConfiguredLoop(t, []any{map[string]any{"id": "main", "sessionId": "config-exact-dispose", "model": "mock"}}); err != nil {
				t.Fatalf("mount: %v", err)
			}
			<-openBlocked
			disposal := make(chan error, 1)
			go func() { disposal <- env.loopFiber.DisposeAsync(context.Background()) }()
			waitFor(t, "teardown to begin", func() bool { return !env.loop.ownership.isActive() })
			close(openRelease)
			if err := <-disposal; err != nil {
				t.Fatalf("dispose: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			if _, ok := env.agents.Get("config-exact-dispose"); ok {
				t.Fatal("the abandoned open must not publish an agent")
			}
			if env.failureCount() != 0 {
				t.Fatalf("failures %+v", env.failures)
			}
		})
	}
}

// "config-driven create uses a fresh ${id}-session-<uuid> per run
// (restart-safe)".
func TestConfigSessionIDFreshSessionIDPerRun(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("cfg"))),
		[]any{map[string]any{"id": "cfg", "provider": "mock", "model": "mock"}}, nil)
	waitFor(t, "the configured agent", func() bool { return len(env.agents.List()) == 1 })
	first := env.agents.List()[0]
	if first.ID() != first.Session().ID() {
		t.Fatalf("id %s session %s", first.ID(), first.Session().ID())
	}
	if !strings.HasPrefix(string(first.Session().ID()), "cfg-session-") || len(string(first.Session().ID())) != len("cfg-session-")+36 {
		t.Fatalf("id %q", first.Session().ID())
	}
	if _, ok := env.agents.Get("cfg"); ok {
		t.Fatal("the config label is not an identity")
	}
	send(t, first, "q")
	waitIdle(t, first)

	second := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("cfg2"))),
		[]any{map[string]any{"id": "cfg", "provider": "mock", "model": "mock"}}, nil)
	waitFor(t, "the second configured agent", func() bool { return len(second.agents.List()) == 1 })
	other := second.agents.List()[0]
	if other.Session().ID() == first.Session().ID() {
		t.Fatal("a fresh run must generate a new session id")
	}
	send(t, other, "q2")
	waitIdle(t, other)
}

// "config-driven resumeSessionId continues a persisted session".
func TestConfigSessionIDResumesAPersistedSession(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("first")), chunksEntry(textResponse("second"))), []any{}, nil)
	handle, err := env.agents.Create(env.root, agent.CreateAgentOptions{
		SessionID: "sticky-1", AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, handle.Agent, "remember me")
	waitIdle(t, handle.Agent)
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}

	second := newConfigEnvSharing(t, env.backend, newMockAdapter(chunksEntry(textResponse("second"))),
		[]any{map[string]any{"id": "main", "provider": "mock", "model": "mock", "resumeSessionId": "sticky-1"}})
	resumed := waitAgent(t, second, "sticky-1")
	if resumed.ID() != "sticky-1" || resumed.Session().ID() != "sticky-1" {
		t.Fatalf("id %s session %s", resumed.ID(), resumed.Session().ID())
	}
	messages, err := resumed.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(requestTextOfMessages(messages), "remember me") {
		t.Fatal("the resumed history lost the prior turn")
	}
}

// "config-driven resume $label" (it.each over the recorded/configured effort).
func TestConfigSessionIDResumeRouteEffort(t *testing.T) {
	cases := []struct {
		name     string
		route    map[string]any
		expected llm.ReasoningEffortID
		appended int
	}{
		{"preserves the recorded effort on the same configured route", map[string]any{"provider": "mock", "model": "mock"}, "high", 0},
		{"applies an explicit configured effort", map[string]any{"provider": "mock", "model": "mock", "reasoningEffort": "low"}, "low", 1},
		{"keeps the recorded choice without a configured route", map[string]any{}, "high", 0},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := newConfigEnv(t, newMockAdapter(chunksEntry(textResponse("first"))), []any{}, nil)
			handle, err := env.agents.Create(env.root, agent.CreateAgentOptions{
				SessionID: "sticky-route", AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
			})
			if err != nil {
				t.Fatal(err)
			}
			send(t, handle.Agent, "remember me")
			waitIdle(t, handle.Agent)
			if err := handle.Agent.Model().Select(agent.ModelSelection{Provider: "mock", Model: "mock", ReasoningEffort: "high"}); err != nil {
				t.Fatal(err)
			}
			if err := handle.Dispose(); err != nil {
				t.Fatal(err)
			}

			agents := []any{map[string]any{"id": "main", "resumeSessionId": "sticky-route"}}
			for key, value := range test.route {
				agents[0].(map[string]any)[key] = value
			}
			second := newConfigEnvSharing(t, env.backend, newMockAdapter(chunksEntry(textResponse("second"))), agents)
			resumed := waitAgent(t, second, "sticky-route")
			current := resumed.Model().Current()
			if current == nil || current.Provider != "mock" || current.Model != "mock" || current.ReasoningEffort != test.expected {
				t.Fatalf("selection %+v", current)
			}
			if got := countEvent(resumed.Session(), "model/selection"); got != 1+test.appended {
				t.Fatalf("model/selection %d", got)
			}
		})
	}
}

// "config-driven resume of a missing session is contained: logs a warning, no
// agent, no crash".
func TestConfigSessionIDMissingResumeIsContained(t *testing.T) {
	env := newConfigEnv(t, newMockAdapter(), nil, nil)
	if err := env.mountConfiguredLoop(t, []any{map[string]any{"id": "main", "provider": "mock", "model": "mock", "resumeSessionId": "does-not-exist"}}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	waitFor(t, "the resume failure report", func() bool { return env.failureCount() == 1 })
	if !env.logs.warned(`config-driven resume of "does-not-exist" failed`) {
		t.Fatalf("logs %+v", env.logs.records)
	}
	if got := len(env.agents.List()); got != 0 {
		t.Fatalf("agents %d", got)
	}
}

// "suppresses the configured-restore failure report once the loop is disposed".
func TestConfigSessionIDSuppressesTheReportAfterDisposal(t *testing.T) {
	openBlocked := make(chan struct{})
	openRelease := make(chan struct{})
	env := newConfigEnv(t, newMockAdapter(), nil, func(base *resumeEnv) {
		base.backend.setHooks(func(hooks *fakePersistHooks) {
			hooks.openBlocks = true
			hooks.openStubborn = true
			hooks.openBlocked = openBlocked
			hooks.openRelease = openRelease
			hooks.openResultErr = errors.New("backend failed after teardown began")
		})
	})
	if err := env.mountConfiguredLoop(t, []any{map[string]any{"id": "main", "sessionId": "config-disposed-report", "model": "mock"}}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	<-openBlocked
	disposal := make(chan error, 1)
	go func() { disposal <- env.loopFiber.DisposeAsync(context.Background()) }()
	// Release the abandoned open only once teardown owns the loop: the failure
	// then lands with ownership inactive and must be dropped.
	waitFor(t, "teardown to begin", func() bool { return !env.loop.ownership.isActive() })
	close(openRelease)
	if err := <-disposal; err != nil {
		t.Fatalf("dispose: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if env.failureCount() != 0 {
		t.Fatalf("failures %+v", env.failures)
	}
}

// keep the persistence import used for hook names in helpers.
var _ = sessionpersistence.AccessRead

// configOverlapEnv mounts the core services, the real jsonl backend and one
// loop row, so a reload can resume what the first run persisted.
func configOverlapEnv(t *testing.T, adapter *mockAdapter) (*harness, cordis.Context) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	if adapter != nil {
		if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
			t.Fatal(err)
		}
	}
	mount(t, root, pluginEntry{jsonl.Plugin{}, map[string]any{"root": t.TempDir(), "compression": "none"}})
	return h, root
}

// logs collects the exported messages of root for a failure dump.
func logs(t *testing.T, root cordis.Context) []string {
	t.Helper()
	sink := &logSink{}
	if _, err := root.LogExporter(sink); err != nil {
		return []string{err.Error()}
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var out []string
	for _, record := range sink.records {
		out = append(out, record.Message)
	}
	return out
}

// blockAgentCleanup installs a cleanup gate on the agent's own fiber (DSH
// `first.ctx.effect(() => async () => { ... })`).
func blockAgentCleanup(t *testing.T, a agent.Agent) (started chan struct{}, release func()) {
	t.Helper()
	startedCh := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	if _, err := a.Ctx().EffectAsyncLabeled("spec cleanup gate", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			once.Do(func() { close(startedCh) })
			<-gate
			return nil
		}}
	}); err != nil {
		t.Fatal(err)
	}
	return startedCh, func() { close(gate) }
}

// "waits for a draining exact-id lifecycle during an overlapping reload".
func TestConfigSessionIDWaitsForADrainingLifecycleDuringOverlap(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("saved")))
	h, root := configOverlapEnv(t, adapter)
	sessionID := "config-exact-overlap"
	agents := []any{map[string]any{"id": "main", "sessionId": sessionID, "provider": "mock", "model": "mock"}}
	firstFiber, err := root.Plugin(&Plugin{}, map[string]any{"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls)})
	if err != nil {
		t.Fatal(err)
	}
	if err := firstFiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	var first agent.Agent
	waitFor(t, "first configured agent", func() bool {
		found, ok := h.agents.Get(session.SessionID(sessionID))
		first = found
		return ok
	})

	cleanupStarted, releaseCleanup := blockAgentCleanup(t, first)
	send(t, first.(*ReactLoopAgent), "persist before replacement")
	waitIdle(t, first.(*ReactLoopAgent))
	if _, err := h.store.Flush(context.Background(), first.Session()); err != nil {
		t.Fatal(err)
	}

	firstDisposal := make(chan error, 1)
	go func() { firstDisposal <- firstFiber.DisposeAsync(context.Background()) }()
	<-cleanupStarted
	if first.Status() != agent.StatusIdle {
		t.Fatalf("status %s", first.Status())
	}
	var mu sync.Mutex
	var failures []error
	if _, err := root.On(EventConfigStartFailed, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 1 {
			if payload, ok := args[0].(ConfigStartFailedPayload); ok {
				mu.Lock()
				failures = append(failures, payload.Error)
				mu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	secondFiber, err := root.Plugin(&Plugin{}, map[string]any{"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls)})
	if err != nil {
		t.Fatalf("overlapping reload: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	t.Logf("second fiber state=%v", secondFiber.State())
	if live, ok := h.agents.Get(session.SessionID(sessionID)); !ok || live != first {
		t.Fatalf("the draining agent was replaced: %v", live)
	}
	mu.Lock()
	if len(failures) != 0 {
		t.Fatalf("startup failures %v", failures)
	}
	mu.Unlock()

	releaseCleanup()
	if err := <-firstDisposal; err != nil {
		t.Fatalf("first disposal: %v", err)
	}
	var second agent.Agent
	// Observation budget, not a product deadline: how long the harness waits
	// for the reload it just released to publish its agent. -race inflates the
	// reload's own startup, so the window scales with the build; the assertion
	// below still requires that the reloaded agent appears and takes over.
	deadline := time.Now().Add(scaledWallClock(3 * time.Second))
	for time.Now().Before(deadline) {
		if found, ok := h.agents.Get(session.SessionID(sessionID)); ok && found != first {
			second = found
			break
		}
		time.Sleep(time.Millisecond)
	}
	if second == nil {
		mu.Lock()
		loop, _ := cordis.Get(root, Key)
		t.Fatalf("the reloaded agent never appeared; failures %v loop=%v fiberState=%v err=%v logs %+v", failures, loop != nil, secondFiber.State(), secondFiber.Error(), logs(t, root))
		mu.Unlock()
	}
	messages, err := second.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	var flat strings.Builder
	for _, message := range messages {
		for _, block := range message.Content {
			flat.WriteString(block.Text)
			flat.WriteString("\n")
		}
	}
	if !strings.Contains(flat.String(), "persist before replacement") {
		t.Fatalf("the reloaded history lost the persisted turn: %q", flat.String())
	}
	mu.Lock()
	if len(failures) != 0 {
		t.Fatalf("startup failures %v", failures)
	}
	mu.Unlock()
	if err := secondFiber.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// "cancels an exact-id reload while the prior lifecycle is still draining".
func TestConfigSessionIDCancelsAReloadDuringTheDrain(t *testing.T) {
	h, root := configOverlapEnv(t, newMockAdapter(chunksEntry(textResponse("unused"))))
	sessionID := "config-exact-cancel"
	agents := []any{map[string]any{"id": "main", "sessionId": sessionID, "provider": "mock", "model": "mock"}}
	firstFiber, err := root.Plugin(&Plugin{}, map[string]any{"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls)})
	if err != nil {
		t.Fatal(err)
	}
	if err := firstFiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	var first agent.Agent
	waitFor(t, "first configured agent", func() bool {
		found, ok := h.agents.Get(session.SessionID(sessionID))
		first = found
		return ok
	})
	cleanupStarted, releaseCleanup := blockAgentCleanup(t, first)
	if err := first.Inject(userMessage("persist before cancellation")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Flush(context.Background(), first.Session()); err != nil {
		t.Fatal(err)
	}
	firstDisposal := make(chan error, 1)
	go func() { firstDisposal <- firstFiber.DisposeAsync(context.Background()) }()
	<-cleanupStarted
	if first.Status() != agent.StatusIdle {
		t.Fatalf("status %s", first.Status())
	}
	secondFiber, err := root.Plugin(&Plugin{}, map[string]any{"agents": agents, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls)})
	if err != nil {
		t.Fatalf("overlapping reload: %v", err)
	}
	if err := secondFiber.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if live, ok := h.agents.Get(session.SessionID(sessionID)); !ok || live != first {
		t.Fatalf("the cancelled reload replaced the agent: %v", live)
	}
	releaseCleanup()
	if err := <-firstDisposal; err != nil {
		t.Fatalf("first disposal: %v", err)
	}
	if live, ok := h.agents.Get(session.SessionID(sessionID)); ok {
		t.Fatalf("the agent survived the drain: %v", live)
	}
}
