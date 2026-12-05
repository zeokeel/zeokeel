// Test harness for the Schedule port: the real storage / domain composition on
// the JSON backend with a controllable clock (DSH's tests suspend real time
// with the runner's fake timers).

package schedule

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// fakeTimer is one armed wakeup of the fake clock.
type fakeTimer struct {
	deadline int64
	fire     func()
	stopped  bool
}

// fakeClock is a manually advanced Clock.
type fakeClock struct {
	mu     sync.Mutex
	now    int64
	timers []*fakeTimer
}

// Now implements Clock.
func (c *fakeClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc implements Clock.
func (c *fakeClock) AfterFunc(delay stdtime.Duration, fn func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{deadline: c.now + delay.Milliseconds(), fire: fn}
	c.timers = append(c.timers, timer)
	return fakeTimerHandle{c: c, timer: timer}
}

// timerCount reports how many timers remain armed.
func (c *fakeClock) timerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, timer := range c.timers {
		if !timer.stopped {
			count++
		}
	}
	return count
}

// Set moves the clock without firing timers and keeps every armed timer's
// remaining delay (DSH vi.setSystemTime: a rollback moves pending deadlines
// sooner in wall-clock terms).
func (c *fakeClock) Set(value int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, timer := range c.timers {
		remaining := timer.deadline - c.now
		if remaining < 0 {
			remaining = 0
		}
		timer.deadline = value + remaining
	}
	c.now = value
}

// Advance moves the clock and fires every timer that became due, in deadline
// order (DSH advanceTimersByTimeAsync).
func (c *fakeClock) Advance(t *testing.T, milliseconds int64) {
	t.Helper()
	c.mu.Lock()
	c.now += milliseconds
	due := make([]*fakeTimer, 0, len(c.timers))
	remaining := c.timers[:0]
	for _, timer := range c.timers {
		if !timer.stopped && timer.deadline <= c.now {
			due = append(due, timer)
			continue
		}
		if !timer.stopped {
			remaining = append(remaining, timer)
		}
	}
	c.timers = remaining
	c.mu.Unlock()
	for _, timer := range due {
		_ = timer.fire
		timer.fire()
	}
}

// fakeTimerHandle is one armed fake timer.
type fakeTimerHandle struct {
	c     *fakeClock
	timer *fakeTimer
}

// Stop implements Timer.
func (h fakeTimerHandle) Stop() bool {
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	if h.timer.stopped {
		return false
	}
	h.timer.stopped = true
	return true
}

// fakePersistence serves header-only session snapshots and records stats.
type fakePersistence struct {
	sessionpersistence.SessionPersistence
	mu      sync.Mutex
	headers map[string]session.SessionHeader
	stats   int
	statIDs []string
	// statFn overrides the header observation for one or more calls.
	statFn func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error)
}

// Stat implements SessionPersistence.
func (p *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	p.stats++
	p.statIDs = append(p.statIDs, string(id))
	hook := p.statFn
	p.mu.Unlock()
	if hook != nil {
		return hook(string(id))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	header, ok := p.headers[string(id)]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: header}, nil
}

// List implements SessionPersistence over the registered headers (the
// Workspace bootstrap lists stored Sessions).
func (p *fakePersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]sessionpersistence.SessionPersistenceSnapshot, 0, len(p.headers))
	for _, header := range p.headers {
		out = append(out, sessionpersistence.SessionPersistenceSnapshot{Header: header})
	}
	return out, nil
}

// add registers one stored Session header.
func (p *fakePersistence) add(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.headers == nil {
		p.headers = map[string]session.SessionHeader{}
	}
	p.headers[id] = session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 0,
	}
}

// statsCount reports how many stats ran.
func (p *fakePersistence) statsCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// statCalls lists the identities inspected so far.
func (p *fakePersistence) statCalls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.statIDs...)
}

// setStat replaces the header observation.
func (p *fakePersistence) setStat(hook func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statFn = hook
}

// fakeController is the Session activation provider fixture (DSH's harness
// replaces `sessionController` with mocks).
type fakeController struct {
	mu        sync.Mutex
	creates   []sessioncontroller.SessionCreateRequest
	agents    map[string]coreagent.Agent
	resolveFn func(id string) sessioncontroller.ApiSessionAgentResult
	createFn  func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error)
	resolves  int
}

// ResolveAgent implements the Session activation provider.
func (c *fakeController) ResolveAgent(sessionID session.SessionID) sessioncontroller.ApiSessionAgentResult {
	c.mu.Lock()
	hook := c.resolveFn
	c.resolves++
	c.mu.Unlock()
	if hook != nil {
		return hook(string(sessionID))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if agent, ok := c.agents[string(sessionID)]; ok {
		return sessioncontroller.ApiSessionAgentResult{Agent: agent}
	}
	return sessioncontroller.ApiSessionAgentResult{
		Error: gateway.NewRemoteError("session/not-found", "missing Session",
			map[string]any{"sessionId": string(sessionID)}),
	}
}

// Create implements the Session activation provider.
func (c *fakeController) Create(_ *gateway.Invocation, request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
	c.mu.Lock()
	c.creates = append(c.creates, request)
	hook := c.createFn
	c.mu.Unlock()
	if hook != nil {
		return hook(request)
	}
	return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
}

// setAgent registers one resolvable live Agent.
func (c *fakeController) setAgent(id string, agent coreagent.Agent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agents[id] = agent
}

// setResolve replaces the resolution observation.
func (c *fakeController) setResolve(hook func(id string) sessioncontroller.ApiSessionAgentResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolveFn = hook
}

// setCreate replaces the creation provider.
func (c *fakeController) setCreate(hook func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.createFn = hook
}

// resolveCount reports how many resolutions ran.
func (c *fakeController) resolveCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolves
}

// createHook returns the current creation provider.
func (c *fakeController) createHook() func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.createFn == nil {
		return func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
			return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
		}
	}
	return c.createFn
}

// createCount reports how many creations ran.
func (c *fakeController) createCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.creates)
}

// created lists the recorded creation requests.
func (c *fakeController) created() []sessioncontroller.SessionCreateRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]sessioncontroller.SessionCreateRequest{}, c.creates...)
}

// scheduleHarness is one mounted Schedule service over a temporary home.
type scheduleHarness struct {
	ctx         cordis.Context
	root        string
	file        string
	clock       *fakeClock
	persistence *fakePersistence
	service     *ScheduleService
	controller  *fakeController
	changes     int
	mu          sync.Mutex

	// fiber is the plugin fiber that owns the service when the case mounted it
	// as a row; nil when the service activated directly on the root Context.
	fiber *cordis.Fiber

	flushMu        sync.Mutex
	flushes        int
	flushHook      func(*session.Session) error
	flushHookQueue []func(*session.Session) error
	flushDisposer  *cordis.Disposer

	logMu     sync.Mutex
	warnLogs  []string
	errorLogs []string
	warnHook  func(string)
}

// captureWarnings records every warning the context exports.
type captureWarnings struct{ harness *scheduleHarness }

// Export implements the kernel LogExporter.
func (e captureWarnings) Export(record cordis.LogRecord) {
	switch record.Level {
	case cordis.LogWarn:
		e.harness.logMu.Lock()
		e.harness.warnLogs = append(e.harness.warnLogs, record.Message)
		hook := e.harness.warnHook
		e.harness.logMu.Unlock()
		if hook != nil {
			hook(record.Message)
		}
	case cordis.LogError:
		e.harness.logMu.Lock()
		e.harness.errorLogs = append(e.harness.errorLogs, record.Message)
		e.harness.logMu.Unlock()
	}
}

// errors lists the error-level messages recorded so far.
func (h *scheduleHarness) errors() []string {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	return append([]string{}, h.errorLogs...)
}

// warnings lists the warning messages recorded so far.
func (h *scheduleHarness) warnings() []string {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	return append([]string{}, h.warnLogs...)
}

// recordFlush observes one `session/flush` participation.
func (h *scheduleHarness) recordFlush(target *session.Session) error {
	h.flushMu.Lock()
	h.flushes++
	hook := h.flushHook
	if len(h.flushHookQueue) > 0 {
		hook = h.flushHookQueue[0]
		h.flushHookQueue = h.flushHookQueue[1:]
	}
	h.flushMu.Unlock()
	if hook != nil {
		return hook(target)
	}
	return nil
}

// pushFlushHook queues one flush participation that runs once, ahead of the
// standing hook (DSH `flush.mockImplementationOnce`).
func (h *scheduleHarness) pushFlushHook(hook func(*session.Session) error) {
	h.flushMu.Lock()
	defer h.flushMu.Unlock()
	h.flushHookQueue = append(h.flushHookQueue, hook)
}

// setFlushParticipates registers or removes the durability participant, so a
// Flush can report that no listener acknowledged the reminder.
func (h *scheduleHarness) setFlushParticipates(participates bool) {
	h.flushMu.Lock()
	disposer := h.flushDisposer
	h.flushMu.Unlock()
	if !participates {
		if disposer != nil {
			disposer.Dispose()
			h.flushMu.Lock()
			h.flushDisposer = nil
			h.flushMu.Unlock()
		}
		return
	}
	if disposer != nil {
		return
	}
	registered, err := session.OnFlush(h.ctx, func(_ context.Context, target *session.Session) error {
		return h.recordFlush(target)
	})
	if err != nil {
		return
	}
	h.flushMu.Lock()
	h.flushDisposer = registered
	h.flushMu.Unlock()
}

// flushCount reports how many flushes participated.
func (h *scheduleHarness) flushCount() int {
	h.flushMu.Lock()
	defer h.flushMu.Unlock()
	return h.flushes
}

// setFlushHook replaces the durability participation.
func (h *scheduleHarness) setFlushHook(hook func(*session.Session) error) {
	h.flushMu.Lock()
	defer h.flushMu.Unlock()
	h.flushHook = hook
}

// addAgent builds one resolvable Agent for a stored Session.
func (h *scheduleHarness) addAgent(t *testing.T, id string) *HarnessAgent {
	t.Helper()
	agent := agentFor(t, h.ctx, id, nil)
	h.controller.setAgent(id, agent)
	return agent
}

// boot mounts the service over root.
func boot(t *testing.T, root string, config *Config) *scheduleHarness {
	t.Helper()
	h, err := tryBoot(t, root, config)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// bootWithOptions mounts the service without a Session-controller binding
// (DSH `harness({ sessionController: false })`).
func bootWithoutController(t *testing.T, root string, config *Config, seeded []ScheduleTask) *scheduleHarness {
	t.Helper()
	h, err := tryBootFull(t, root, config, seeded, false)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// bootSeeded mounts the service over root with tasks stored beforehand.
func bootSeeded(t *testing.T, root string, config *Config, tasks []ScheduleTask) *scheduleHarness {
	t.Helper()
	h, err := tryBootWithSeed(t, root, config, tasks)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tryBoot(t *testing.T, root string, config *Config) (*scheduleHarness, error) {
	return tryBootWithSeed(t, root, config, nil)
}

func tryBootWithSeed(t *testing.T, root string, config *Config, seeded []ScheduleTask) (*scheduleHarness, error) {
	return tryBootFull(t, root, config, seeded, true)
}

func tryBootFull(t *testing.T, root string, config *Config, seeded []ScheduleTask, withController bool) (*scheduleHarness, error) {
	t.Helper()
	return tryBootGate(t, root, config, seeded, withController, nil)
}

// bootOptions are the varying seams of one harness mount.
type bootOptions struct {
	root           string
	config         *Config
	seeded         []ScheduleTask
	withController bool
	hooks          *gateHooks
	// asRow mounts the Schedule service through a plugin fiber (DSH
	// `ctx.plugin(ScheduleService)`) so a case can dispose and remount it; the
	// default activates it directly on the root Context.
	asRow bool
	// extra runs after the standard services are mounted and before the
	// Schedule service activates.
	extra func(*scheduleHarness, cordis.Context) error
	// everySessionStored reports every inspected Session identity as stored
	// (DSH's harness `stat` default), instead of only the registered headers.
	everySessionStored bool
	// mountWorkspace mounts the real Workspace registry so archive admission
	// dispatches through the production waterfall and parallel paths.
	mountWorkspace bool
}

// gateHooks are the per-primitive traps of the gated backend (DSH
// tests/helpers gatedScheduleBackend): the hook runs before the write reaches
// the medium, so a case can hold a row write open or reject one.
type gateHooks struct {
	putRecord     func(table, key string) error
	deleteRecord  func(table, key string) error
	deleteRecords func(table string, keys []string) error
}

// gatedBackend wraps a backend's units with the case's traps.
type gatedBackend struct {
	inner storage.StorageBackend
	hooks *gateHooks
}

// KV implements storage.StorageBackend.
func (b gatedBackend) KV() storage.KvFacet { return b }

// Close implements storage.StorageBackend.
func (b gatedBackend) Close() error { return b.inner.Close() }

// Open implements storage.KvFacet.
func (b gatedBackend) Open(descriptor storage.KvUnitDescriptor) (storage.KvUnit, error) {
	unit, err := b.inner.KV().Open(descriptor)
	if err != nil || b.hooks == nil {
		return unit, err
	}
	return gatedUnit{KvUnit: unit, hooks: b.hooks, table: descriptor.Name}, nil
}

// gatedUnit traps one unit's writes.
type gatedUnit struct {
	storage.KvUnit
	hooks *gateHooks
	table string
}

// PutRecord implements storage.KvUnit.
func (u gatedUnit) PutRecord(table, key string, value any) error {
	if u.hooks.putRecord != nil {
		if err := u.hooks.putRecord(table, key); err != nil {
			return err
		}
	}
	return u.KvUnit.PutRecord(table, key, value)
}

// DeleteRecord implements storage.KvUnit.
func (u gatedUnit) DeleteRecord(table, key string) error {
	if u.hooks.deleteRecord != nil {
		if err := u.hooks.deleteRecord(table, key); err != nil {
			return err
		}
	}
	return u.KvUnit.DeleteRecord(table, key)
}

// DeleteRecords implements storage.KvUnit.
func (u gatedUnit) DeleteRecords(table string, keys []string) error {
	if u.hooks.deleteRecords != nil {
		if err := u.hooks.deleteRecords(table, keys); err != nil {
			return err
		}
	}
	return u.KvUnit.DeleteRecords(table, keys)
}

// tryBootGate mounts the service over a backend whose writes pass through
// hooks.
func tryBootGate(t *testing.T, root string, config *Config, seeded []ScheduleTask, withController bool, hooks *gateHooks) (*scheduleHarness, error) {
	t.Helper()
	return tryBootWith(t, bootOptions{root: root, config: config, seeded: seeded, withController: withController, hooks: hooks})
}

// tryBootWith mounts the service over the case's seams.
func tryBootWith(t *testing.T, options bootOptions) (*scheduleHarness, error) {
	t.Helper()
	root := options.root
	config := options.config
	seeded := options.seeded
	withController := options.withController
	hooks := options.hooks
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		return nil, err
	}
	hub, _ := ctx.Get(storage.Key)
	backend := storage.StorageBackend(storagejson.NewJSONStorageBackend(root))
	if hooks != nil {
		backend = gatedBackend{inner: backend, hooks: hooks}
	}
	if _, err := hub.Backend.Register("json", backend); err != nil {
		return nil, err
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		return nil, err
	}
	persistence := &fakePersistence{}
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence)); err != nil {
		return nil, err
	}
	controller := &fakeController{agents: map[string]coreagent.Agent{}}
	harness := &scheduleHarness{ctx: ctx, root: root, file: filepath.Join(root, "schedule.json"),
		clock: &fakeClock{now: mustMillis(t, "2026-09-16T00:00:00.000Z")}, persistence: persistence,
		controller: controller}

	if _, err := ctx.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		return nil, err
	}
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		return nil, err
	}
	disposer, err := session.OnFlush(ctx, func(_ context.Context, target *session.Session) error {
		return harness.recordFlush(target)
	})
	if err != nil {
		return nil, err
	}
	harness.flushDisposer = disposer
	if _, err := ctx.Plugin(&coreagent.Plugin{}, nil); err != nil {
		return nil, err
	}
	if logger, ok := ctx.Get(cordis.LoggerKey); ok && logger != nil {
		logger.Exporter(captureWarnings{harness: harness})
	}
	if _, err := ctx.On(EvChanged, func([]cordis.Value) cordis.EventResult {
		harness.mu.Lock()
		harness.changes++
		harness.mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if options.everySessionStored {
		persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
			return storedSessionOf(id, nil), nil
		})
	}
	if options.mountWorkspace {
		if _, err := ctx.Plugin(workspace.Plugin{}, nil); err != nil {
			return nil, err
		}
	}
	if len(seeded) > 0 {
		seedTasks(t, ctx, seeded)
	}
	if options.extra != nil {
		if err := options.extra(harness, ctx); err != nil {
			return nil, err
		}
	}
	resolved := Config{}
	if config != nil {
		resolved = *config
	}
	activation := ActivateOptions{Clock: harness.clock, Config: resolved}
	if withController {
		activation.Controller = controller
	}
	if options.asRow {
		fiber, err := ctx.Plugin(testScheduleRow{options: activation}, nil)
		if err != nil {
			return nil, err
		}
		harness.fiber = fiber
	} else if err := ActivateWith(ctx, activation); err != nil {
		return nil, err
	}
	service, ok := ctx.Get(Key)
	if !ok || service == nil {
		// A row-mounted service that failed to activate records its failure on
		// the fiber; report that instead of a bare miss.
		if harness.fiber != nil {
			if failure := harness.fiber.Error(); failure != nil {
				return nil, failure
			}
		}
		return nil, os.ErrNotExist
	}
	harness.service = service
	return harness, nil
}

// addStoredSession registers one stored Session header for target validation.
func (h *scheduleHarness) addStoredSession(id string) { h.persistence.add(id) }

// changeCount reports how many `schedule/changed` events the harness observed.
func (h *scheduleHarness) changeCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.changes
}

// writeUnit seeds one whole-unit document verbatim.
func writeUnit(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readUnit reads the unit document text.
func readUnit(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// storedRows decodes the stored task rows of one unit document.
func storedRows(t *testing.T, text string) map[string]any {
	t.Helper()
	var document struct {
		Unit struct {
			Name    string `json:"name"`
			Version int    `json:"version"`
		} `json:"unit"`
		Global any                       `json:"global"`
		Tables map[string]map[string]any `json:"tables"`
	}
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatal(err)
	}
	return document.Tables["tasks"]
}

// unitDocument is the inspected envelope of one stored unit.
type unitDocument struct {
	Unit struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
	} `json:"unit"`
	Global any                       `json:"global"`
	Tables map[string]map[string]any `json:"tables"`
}

// decodeUnit decodes one whole-unit document.
func decodeUnit(t *testing.T, text string) unitDocument {
	t.Helper()
	var document unitDocument
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatal(err)
	}
	return document
}

// unitVersion reports the envelope version of one unit document.
func unitVersion(t *testing.T, text string) int {
	t.Helper()
	var document struct {
		Unit struct {
			Version int `json:"version"`
		} `json:"unit"`
	}
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatal(err)
	}
	return document.Unit.Version
}

// waitFor polls condition until it holds or the deadline passes.
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := stdtime.Now().Add(2 * stdtime.Second)
	for stdtime.Now().Before(deadline) {
		if condition() {
			return
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	t.Fatal("condition did not hold within the deadline")
}
