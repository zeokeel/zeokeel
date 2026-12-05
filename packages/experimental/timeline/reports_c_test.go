// Port of DSH packages/experimental/timeline/tests/reports.spec.ts, lines
// 1013–1287 ("restores successful thresholds and uncovered short work in a
// fresh Host" through "bounds concurrent summaries queued by multiple
// Sessions"), plus the fixture.ts Adapter those cases drive.
//
// Go-only test seams: rpcClock freezes Timeline's clock (clock.go) and, via a
// linkname to the Session's `nowMillis`, the Session event clock, which is
// what DSH's `vi.useFakeTimers({ toFake: ['Date', 'setTimeout', ...] })`
// does to both. rpcAdvance fires due timers in deadline order and lets the
// asynchronous work each one starts settle before the next, as
// `vi.advanceTimersByTimeAsync` awaits between timers.

package timeline

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	stdtime "time"
	_ "unsafe"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// ---- frozen clock ----

type rpcClock struct {
	mu     sync.Mutex
	now    float64
	seq    int
	timers []*rpcTimer
}

type rpcTimer struct {
	clock   *rpcClock
	due     float64
	seq     int
	fire    func()
	stopped bool
}

func (c *rpcClock) Now() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rpcClock) AfterFunc(d stdtime.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	timer := &rpcTimer{clock: c, due: c.now + float64(d/stdtime.Millisecond), seq: c.seq, fire: f}
	c.timers = append(c.timers, timer)
	return timer
}

func (t *rpcTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped {
		return false
	}
	t.stopped = true
	t.clock.timers = slices.DeleteFunc(t.clock.timers, func(item *rpcTimer) bool { return item == t })
	return true
}

// pending is `vi.getTimerCount()`.
func (c *rpcClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// rpcInstallClock freezes Timeline's and the Session's clocks for one test.
func rpcInstallClock(t *testing.T) *rpcClock {
	t.Helper()
	clock := &rpcClock{now: float64(stdtime.Now().UnixMilli()) + 1000}
	restore := SetClock(clock)
	saved := rpbSessionNow
	rpbSessionNow = func() int64 { return int64(clock.Now()) }
	t.Cleanup(func() {
		rpbSessionNow = saved
		restore()
	})
	return clock
}

// ---- scripted adapter (DSH fixture.ts Adapter) ----

type rpcCall struct{ name, arguments string }

type rpcAdapter struct {
	mu           sync.Mutex
	main         []*llm.GenerateOptions
	checks       []*llm.GenerateOptions
	ready        chan struct{}
	release      chan struct{}
	checkStarted chan struct{}
	checkRelease chan struct{}
	answer       string
	calls        int
	steps        int
	active       int
	peak         int
	mainActions  map[int]func(*llm.GenerateOptions) []rpcCall
	counts       map[string]int
}

func rpcNewAdapter() *rpcAdapter {
	return &rpcAdapter{
		ready: make(chan struct{}), release: make(chan struct{}), checkStarted: make(chan struct{}),
		answer: `{"progress":["The session recovery fix is in place.","Next, check recovery after restart."],"uncertainties":[],"userActions":[]}`,
		calls:  1, steps: 1, mainActions: map[int]func(*llm.GenerateOptions) []rpcCall{}, counts: map[string]int{},
	}
}

func rpcClose(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (a *rpcAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if !llm.IsAgentLoopRequest(options) {
			a.mu.Lock()
			a.checks = append(a.checks, options)
			a.active++
			a.peak = max(a.peak, a.active)
			started, hold, answer := a.checkStarted, a.checkRelease, a.answer
			a.mu.Unlock()
			defer func() {
				a.mu.Lock()
				a.active--
				a.mu.Unlock()
			}()
			rpcClose(started)
			if hold != nil {
				select {
				case <-hold:
				case <-options.Signal.Done():
				}
			}
			if options.Signal != nil && options.Signal.Err() != nil {
				yield(llm.StreamChunk{}, context.Cause(options.Signal))
				return
			}
			for _, chunk := range textChunksOf(answer) {
				if !yield(chunk, nil) {
					return
				}
			}
			return
		}
		a.mu.Lock()
		a.main = append(a.main, options)
		id := options.SessionID
		step := a.counts[id]
		a.counts[id] = step + 1
		action := a.mainActions[step]
		useCalls := action != nil || (step < a.steps && a.calls > 0)
		count := a.calls
		ready, release := a.ready, a.release
		a.mu.Unlock()
		if useCalls {
			var calls []rpcCall
			if action != nil {
				calls = action(options)
			} else {
				for range count {
					calls = append(calls, rpcCall{"echo", "{}"})
				}
			}
			for index, call := range calls {
				callID := llm.ToolCallID(id + "-" + itoa(step) + "-" + itoa(index))
				if !yield(llm.BlockEndChunk(index, llm.ToolCallBlock(callID, call.name, call.arguments)), nil) {
					return
				}
			}
			yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil), nil)
			return
		}
		rpcClose(ready)
		select {
		case <-release:
		case <-options.Signal.Done():
		}
		if options.Signal.Err() != nil {
			yield(llm.StreamChunk{}, context.Cause(options.Signal))
			return
		}
		for _, chunk := range textChunksOf("Main task finished.") {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (a *rpcAdapter) snapshot() (main, checks []*llm.GenerateOptions, active, peak int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.main), slices.Clone(a.checks), a.active, a.peak
}

func (a *rpcAdapter) checkSessions() []string {
	_, checks, _, _ := a.snapshot()
	out := []string{}
	for _, check := range checks {
		out = append(out, check.SessionID)
	}
	return out
}

// rearm replaces the ready/release pair for the next held main request.
func (a *rpcAdapter) rearm() {
	a.mu.Lock()
	a.ready, a.release = make(chan struct{}), make(chan struct{})
	a.mu.Unlock()
}

func (a *rpcAdapter) releaseMain() {
	a.mu.Lock()
	release := a.release
	a.mu.Unlock()
	rpcClose(release)
}

// ---- host (DSH fixture.ts setup) ----

type rpcHost struct {
	*timelineFixture
	a        *rpcAdapter
	clock    *rpcClock
	handle   *coreagent.AgentHandle
	plugin   *cordis.Fiber
	config   map[string]any
	events   atomic.Int64
	closed   atomic.Bool
	registry *coreagent.AgentRegistry
}

// rpcConfig is fixture.ts's `{ intervalMs: 60000, rollupFactors, ...config }`.
func rpcConfig(overrides map[string]any) map[string]any {
	config := map[string]any{"intervalMs": float64(60000)}
	if interval, ok := overrides["intervalMs"]; ok && interval == float64(86400000) {
		config["rollupFactors"] = []any{}
	} else {
		config["rollupFactors"] = []any{float64(5), float64(12), float64(24)}
	}
	for key, value := range overrides {
		config[key] = value
	}
	return config
}

// rpcSetup composes a host; resumeID restores that Session instead of
// creating one.
func rpcSetup(t *testing.T, clock *rpcClock, overrides map[string]any, adapter *rpcAdapter, root, sessionID string, resume bool) *rpcHost {
	t.Helper()
	if adapter == nil {
		adapter = rpcNewAdapter()
	}
	if root == "" {
		root = t.TempDir()
	}
	h := &rpcHost{timelineFixture: &timelineFixture{t: t, root: root, adapter: &timelineAdapter{}}, a: adapter, clock: clock, config: rpcConfig(overrides)}
	h.ctx = cordis.Root()
	t.Cleanup(h.close)
	if err := agentlooptestkit.MountDependencies(h.ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := h.ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{"root": root + "/sessions", "compression": "none"}); err != nil {
		t.Fatalf("persistence: %v", err)
	}
	h.llm, _ = cordis.Get(h.ctx, llm.Key)
	h.tools, _ = cordis.Get(h.ctx, tools.Key)
	h.sessions, _ = cordis.Get(h.ctx, session.Key)
	if _, err := h.llm.RegisterAdapter(h.ctx, []string{"fixture"}, adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if _, err := h.tools.Register(h.ctx, delTool(t, "echo", "Read a fixture", func() string { return "Fixture read complete" })); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.OnWithOptions(h.ctx, session.EventSessionEvent, cordis.EventOptions{Global: true}, func([]cordis.Value) cordis.EventResult {
		h.events.Add(1)
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	h.load()
	if _, err := agentlooptestkit.MountHarness(h.ctx); err != nil {
		t.Fatalf("harness: %v", err)
	}
	h.registry, _ = cordis.Get(h.ctx, coreagent.Key)
	options := &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"}
	var err error
	if resume {
		h.handle, err = h.registry.Resume(h.ctx, coreagent.ResumeAgentOptions{ResumeSessionID: session.SessionID(sessionID), AgentOptions: options})
	} else {
		h.handle, err = h.registry.Create(h.ctx, coreagent.CreateAgentOptions{
			SessionID: session.SessionID(sessionID), Meta: &coreagent.CreateAgentMeta{Cwd: root}, AgentOptions: options,
		})
	}
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	h.agent = h.handle.Agent
	return h
}

// load activates the Timeline plugin with the host configuration.
func (h *rpcHost) load() {
	h.t.Helper()
	fiber, err := h.ctx.Plugin(&Plugin{}, h.config)
	if err != nil || fiber.State() != cordis.Active {
		h.t.Fatalf("timeline: %v", err)
	}
	h.plugin = fiber
}

// unload disposes the Timeline plugin (`plugin.dispose()`).
func (h *rpcHost) unload() {
	h.t.Helper()
	if err := h.plugin.DisposeAsync(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *rpcHost) close() {
	if !h.closed.CompareAndSwap(false, true) {
		return
	}
	if registry, ok := cordis.Get(h.ctx, coreagent.Key); ok && registry != nil {
		for _, agent := range registry.List() {
			_ = agent.Cancel(session.AgentCancelCause{Kind: "disposed"}, nil)
		}
		for _, agent := range registry.List() {
			c, cancel := context.WithTimeout(context.Background(), 10*stdtime.Second)
			_ = agent.WhenIdle(c)
			cancel()
		}
	}
	_ = h.ctx.DisposeAll()
}

// create creates another routed Agent.
func (h *rpcHost) create(id string) *coreagent.AgentHandle {
	h.t.Helper()
	handle, err := h.registry.Create(h.ctx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID(id), Meta: &coreagent.CreateAgentMeta{Cwd: h.root},
		AgentOptions: &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"},
	})
	if err != nil {
		h.t.Fatalf("create %s: %v", id, err)
	}
	return handle
}

func (h *rpcHost) followup(agent coreagent.Agent, text string) {
	h.t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"})); err != nil {
		h.t.Fatal(err)
	}
}

func (h *rpcHost) start() { h.followup(h.agent, "Fix session recovery.") }

func (h *rpcHost) whenIdle(agent coreagent.Agent) {
	h.t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	stdtime.Sleep(10 * stdtime.Millisecond)
	if err := agent.WhenIdle(c); err != nil {
		h.t.Fatal(err)
	}
}

// settle waits until no Session event has been published for a short while.
func (h *rpcHost) settle() {
	deadline := stdtime.Now().Add(3 * stdtime.Second)
	last := h.events.Load()
	quiet := 0
	for stdtime.Now().Before(deadline) && quiet < 8 {
		stdtime.Sleep(3 * stdtime.Millisecond)
		if current := h.events.Load(); current != last {
			last, quiet = current, 0
			continue
		}
		quiet++
	}
}

// advance is `vi.advanceTimersByTimeAsync(ms)`.
func (h *rpcHost) advance(ms float64) {
	c := h.clock
	c.mu.Lock()
	target := c.now + ms
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *rpcTimer
		for _, timer := range c.timers {
			if timer.due <= target && (next == nil || timer.due < next.due || timer.due == next.due && timer.seq < next.seq) {
				next = timer
			}
		}
		if next == nil {
			c.now = max(c.now, target)
			c.mu.Unlock()
			h.settle()
			return
		}
		next.stopped = true
		c.timers = slices.DeleteFunc(c.timers, func(item *rpcTimer) bool { return item == next })
		c.now = max(c.now, next.due)
		c.mu.Unlock()
		next.fire()
		h.settle()
	}
}

func rpcCount(s *session.Session, recordType string) int {
	count := 0
	for _, event := range s.Events() {
		if record, ok := session.PluginRecordOf(event); ok && string(record.Type) == recordType {
			count++
		}
	}
	return count
}

// waitRecords is fixture.ts `waitRecords(type, count, sessionId)`.
func (h *rpcHost) waitRecords(recordType string, count int, s *session.Session) {
	h.t.Helper()
	if s == nil {
		s = h.agent.Session()
	}
	deadline := stdtime.Now().Add(15 * stdtime.Second)
	for rpcCount(s, recordType) < count {
		if stdtime.Now().After(deadline) {
			h.t.Fatalf("%s: %d < %d (reports %d, checks %v)", recordType, rpcCount(s, recordType), count, len(h.reportsOf(s)), h.a.checkSessions())
		}
		stdtime.Sleep(2 * stdtime.Millisecond)
	}
	_, _ = h.sessions.Flush(context.Background(), s)
	h.settle()
}

func (h *rpcHost) reportsOf(s *session.Session) []IntervalReport {
	return h.storage().StateOf(s).View.Reports
}

func (h *rpcHost) reports() []IntervalReport { return h.reportsOf(h.agent.Session()) }

func rpcWait(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-stdtime.After(15 * stdtime.Second):
		t.Fatalf("%s did not happen", what)
	}
}

func (h *rpcHost) waitReady() {
	h.a.mu.Lock()
	ready := h.a.ready
	h.a.mu.Unlock()
	rpcWait(h.t, ready, "the held main request")
}

func (h *rpcHost) waitChecking() {
	h.a.mu.Lock()
	started := h.a.checkStarted
	h.a.mu.Unlock()
	rpcWait(h.t, started, "the report request")
}

func (h *rpcHost) waitForMain(count int) {
	h.t.Helper()
	waitFor(h.t, 15*stdtime.Second, func() bool {
		main, _, _, _ := h.a.snapshot()
		return len(main) >= count
	})
}

// running is reports.spec.ts `running(config, adapter)`.
func rpcRunning(t *testing.T, overrides map[string]any, adapter *rpcAdapter) *rpcHost {
	t.Helper()
	clock := rpcInstallClock(t)
	h := rpcSetup(t, clock, overrides, adapter, "", "timeline-"+randomUUID(), false)
	h.start()
	h.waitReady()
	return h
}

func rpcLevels(reports []IntervalReport) []int {
	out := []int{}
	for _, report := range reports {
		out = append(out, report.Level)
	}
	return out
}

func rpcWork(report IntervalReport) float64 {
	if report.WorkMs == nil {
		return -1
	}
	return *report.WorkMs
}

// ---- cases ----

func TestReportsRestoresSuccessfulThresholdsAndUncoveredShortWorkInAFreshHost(t *testing.T) {
	config := map[string]any{"intervalMs": float64(900000), "rollupFactors": []any{float64(4), float64(4)}}
	f := rpcRunning(t, config, nil)
	f.advance(900000)
	f.waitRecords(RecordReport, 1, nil)
	first := f.reports()[0]
	f.a.releaseMain()
	f.whenIdle(f.agent)
	f.a.mu.Lock()
	f.a.mainActions[2] = func(*llm.GenerateOptions) []rpcCall { return []rpcCall{{"echo", "{}"}} }
	f.a.mu.Unlock()
	f.a.rearm()
	f.start()
	f.waitReady()
	f.advance(24000)
	f.a.releaseMain()
	f.whenIdle(f.agent)
	id := string(f.agent.Session().ID())
	f.close()
	f.advance(4 * 3600000)

	adapter := rpcNewAdapter()
	adapter.calls = 0
	next := rpcSetup(t, f.clock, config, adapter, f.root, id, true)
	if got := next.reports(); !reflect.DeepEqual(got, []IntervalReport{first}) {
		t.Fatalf("restored reports = %#v, want %#v", got, first)
	}
	if _, checks, _, _ := adapter.snapshot(); len(checks) != 0 {
		t.Fatalf("checks before work = %d", len(checks))
	}
	next.start()
	next.waitReady()
	next.waitRecords(RecordReport, 4, nil)
	reports := next.reports()
	if !reflect.DeepEqual(reports[0], first) {
		t.Fatalf("first report changed: %#v", reports[0])
	}
	if got := rpcLevels(reports); !reflect.DeepEqual(got, []int{0, 0, 1, 2}) {
		t.Fatalf("levels = %v", got)
	}
	if reports[1].ToolCount != 1 || rpcWork(reports[1]) != 24000 {
		t.Fatalf("short work = %d / %v", reports[1].ToolCount, rpcWork(reports[1]))
	}
	if last := reports[3]; last.ToolCount != 2 || rpcWork(last) != 924000 {
		t.Fatalf("top rollup = %d / %v", last.ToolCount, rpcWork(last))
	}
	_, checks, _, _ := adapter.snapshot()
	if len(checks) != 3 {
		t.Fatalf("checks = %d", len(checks))
	}
	if encoded, _ := json.Marshal(checks[0].Messages); !strings.Contains(string(encoded), "Fixture read complete") {
		t.Fatalf("first check lacks the restored tool result: %s", encoded)
	}
	next.advance(59999)
	if got := len(next.reports()); got != 4 {
		t.Fatalf("reports after 59999ms = %d", got)
	}
}

// rpcKey is a fresh scope key (DSH `{}`).
type rpcKey struct{ _ byte }

func TestReportsSchedulesReportsOnlyForAgentsInThePluginScope(t *testing.T) {
	clock := rpcInstallClock(t)
	f := rpcSetup(t, clock, nil, nil, "", "timeline-root", false)
	f.unload()
	parent := &rpcKey{}
	scoped, err := scope.CreateScope(f.ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scoped.Ctx.Plugin(&Plugin{}, map[string]any{"intervalMs": float64(60000)}); err != nil {
		t.Fatal(err)
	}
	inside := f.create("inside-timeline-scope").Agent
	if _, err := scope.BindScopeParent(inside, parent); err != nil {
		t.Fatal(err)
	}
	if definition, _ := f.tools.Get(ToolTree, inside); definition == nil {
		t.Fatal("the scoped agent has no Timeline tools")
	}
	if definition, _ := f.tools.Get(ToolTree, f.agent); definition != nil {
		t.Fatal("an agent outside the scope sees Timeline tools")
	}
	worker, err := f.registry.Create(f.ctx, coreagent.CreateAgentOptions{
		SessionID: "outside-timeline-worker", Meta: &coreagent.CreateAgentMeta{Origin: session.OriginSubagent},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scope.BindScopeParent(worker.Agent, &rpcKey{}); err != nil {
		t.Fatal(err)
	}
	if definition, _ := f.tools.Get(ToolTree, worker.Agent); definition != nil {
		t.Fatal("an outside worker sees Timeline tools")
	}
	f.ctx.Emit(tools.EventChange)
	if definition, _ := f.tools.Get(ToolTree, worker.Agent); definition != nil {
		t.Fatal("an outside worker sees Timeline tools after a tool change")
	}
	if err := worker.Dispose(); err != nil {
		t.Fatal(err)
	}
	outside, err := f.registry.Create(f.ctx, coreagent.CreateAgentOptions{SessionID: "outside-timeline-scope"})
	if err != nil {
		t.Fatal(err)
	}
	if err := outside.Dispose(); err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(inside.Ctx(), Key)
	if !ok || service == nil || !service.Available(inside.Session()) {
		t.Fatal("the scoped installation cannot store the scoped agent's Session")
	}
	f.start()
	f.followup(inside, "Review inside the preset.")
	f.waitForMain(4)
	f.advance(60000)
	f.waitChecking()
	if got := f.a.checkSessions(); !reflect.DeepEqual(got, []string{"inside-timeline-scope"}) {
		t.Fatalf("checks = %v", got)
	}
}

// rpcScopedPair composes a root installation plus an isolated scoped one and
// a routed Agent bound under the scoped one (reports.spec.ts lines 1085–1134).
func rpcScopedPair(t *testing.T, id string) (*rpcHost, coreagent.Agent, *cordis.Fiber) {
	t.Helper()
	clock := rpcInstallClock(t)
	f := rpcSetup(t, clock, map[string]any{"intervalMs": float64(60000)}, nil, "", "timeline-root", false)
	parent := &rpcKey{}
	sc, err := scope.CreateScope(f.ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A second &Plugin{} is a distinct installation, as a second module copy
	// is in DSH: nothing about ownership is package-global.
	scoped, err := sc.Ctx.Isolate(ServiceName).Plugin(&Plugin{}, map[string]any{"intervalMs": float64(60000)})
	if err != nil || scoped.State() != cordis.Active {
		t.Fatalf("scoped timeline: %v", err)
	}
	agent := f.create(id).Agent
	if _, err := scope.BindScopeParent(agent, parent); err != nil {
		t.Fatal(err)
	}
	return f, agent, scoped
}

func rpcReportScopedOnce(t *testing.T, id string) {
	f, agent, scoped := rpcScopedPair(t, id)
	defer func() { _ = scoped.DisposeAsync(context.Background()) }()
	own, _ := f.tools.Get(ToolTree, agent)
	root, _ := f.tools.Get(ToolTree, f.agent)
	if own == nil || own == root {
		t.Fatalf("scoped tool = %p, root tool = %p", own, root)
	}
	f.followup(agent, "Review inside the preset.")
	f.waitForMain(2)
	f.advance(60000)
	f.waitRecords(RecordReport, 1, agent.Session())
	if got := f.a.checkSessions(); !reflect.DeepEqual(got, []string{id}) {
		t.Fatalf("checks = %v", got)
	}
	if got := len(f.reportsOf(agent.Session())); got != 1 {
		t.Fatalf("reports = %d", got)
	}
}

func TestReportsWritesAScopedAgentReportOnlyOnceWhenARootInstallationAlsoExists(t *testing.T) {
	rpcReportScopedOnce(t, "timeline-shared-projection")
}

func TestReportsLetsTheNearestInstallationOwnAScopedAgentFromASecondCopy(t *testing.T) {
	rpcReportScopedOnce(t, "timeline-second-copy")
}

func rpcTodoDenied(t *testing.T, f *rpcHost, agent coreagent.Agent) {
	t.Helper()
	if definition, _ := f.tools.Get("todo_write", agent); definition != nil {
		t.Fatal("todo_write is visible")
	}
	result := delExec(f.timelineFixture, agent, "todo_write", map[string]any{})
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != CodeToolUnavailable {
		t.Fatalf("todo_write result = %#v", result)
	}
}

func TestReportsOwnsOnlyItsOwnApplicationsAgentsWhenTwoApplicationsShareAWorker(t *testing.T) {
	clock := rpcInstallClock(t)
	first := rpcSetup(t, clock, map[string]any{"intervalMs": float64(60000)}, nil, "", "timeline-first", false)
	second := rpcSetup(t, clock, map[string]any{"intervalMs": float64(60000)}, nil, "", "timeline-second", false)
	for _, f := range []*rpcHost{first, second} {
		if _, err := f.tools.Register(f.ctx, delTool(t, "todo_write", "Inherited Todo", func() string { return "Unexpected write" })); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []*rpcHost{first, second} {
		rpcTodoDenied(t, f, f.agent)
	}
}

func TestReportsHandsAScopedAgentToTheRootInstallationOnceTheScopedInstallationUnloads(t *testing.T) {
	f, agent, scoped := rpcScopedPair(t, "timeline-handoff")
	if _, err := f.tools.Register(f.ctx, delTool(t, "todo_write", "Inherited Todo", func() string { return "Unexpected write" })); err != nil {
		t.Fatal(err)
	}
	own, _ := f.tools.Get(ToolTree, agent)
	root, _ := f.tools.Get(ToolTree, f.agent)
	if own == nil || own == root {
		t.Fatalf("scoped tool = %p, root tool = %p", own, root)
	}
	if err := scoped.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The root installation owns the agent now: it masks and denies todo_write and reports the agent's work.
	rpcTodoDenied(t, f, agent)
	f.followup(agent, "Review after the preset unloads.")
	f.waitForMain(2)
	f.advance(60000)
	f.waitRecords(RecordReport, 1, agent.Session())
	if got := f.a.checkSessions(); !reflect.DeepEqual(got, []string{"timeline-handoff"}) {
		t.Fatalf("checks = %v", got)
	}
}

func TestReportsRollsUpQuietChildrenAfterALiveReloadWithoutAnotherModelRequest(t *testing.T) {
	adapter := rpcNewAdapter()
	adapter.calls = 0
	f := rpcRunning(t, map[string]any{"intervalMs": float64(600000), "rollupFactors": []any{2.5}}, adapter)
	for _, count := range []int{1, 2} {
		f.advance(600000)
		f.waitRecords(RecordReport, count, nil)
	}
	f.advance(240000)
	f.unload()
	f.load()
	f.advance(60000)
	f.waitRecords(RecordReport, 3, nil)
	reports := f.reports()
	if got := rpcLevels(reports); !reflect.DeepEqual(got, []int{0, 0, 1}) {
		t.Fatalf("levels = %v", got)
	}
	if last := reports[2]; last.Source != "no-activity" || rpcWork(last) != 1200000 {
		t.Fatalf("rollup = %s / %v", last.Source, rpcWork(last))
	}
	if _, checks, _, _ := adapter.snapshot(); len(checks) != 0 {
		t.Fatalf("checks = %d", len(checks))
	}
}

func TestReportsDoesNotReportAQuietSessionMerelyBecauseItIsOpenedOrThePluginReloads(t *testing.T) {
	clock := rpcInstallClock(t)
	config := map[string]any{"intervalMs": float64(900000), "rollupFactors": []any{float64(4), float64(4)}}
	f := rpcSetup(t, clock, config, nil, "", "timeline-quiet", false)
	f.advance(8 * 3600000)
	f.unload()
	f.load()
	f.advance(8 * 3600000)
	if got := len(f.reports()); got != 0 {
		t.Fatalf("reports = %d", got)
	}
	if _, checks, _, _ := f.a.snapshot(); len(checks) != 0 {
		t.Fatalf("checks = %d", len(checks))
	}
	if f.agent.Status() != coreagent.StatusIdle {
		t.Fatalf("status = %v", f.agent.Status())
	}
	if f.storage().StateOf(f.agent.Session()).View.Error != nil {
		t.Fatal("a quiet session recorded an error")
	}
}

func TestReportsRecordsATimeoutAndDrainsTheCanceledAuxiliaryStream(t *testing.T) {
	adapter := rpcNewAdapter()
	adapter.checkRelease = make(chan struct{})
	f := rpcRunning(t, map[string]any{"timeoutMs": float64(50)}, adapter)
	f.advance(60000)
	f.waitChecking()
	f.advance(50)
	f.waitRecords(RecordFailure, 1, nil)
	waitFor(t, 5*stdtime.Second, func() bool {
		_, _, active, _ := adapter.snapshot()
		return active == 0
	})
	if got := len(f.reports()); got != 0 {
		t.Fatalf("reports = %d", got)
	}
}

func TestReportsDoesNotRearmADisposedAgentAfterItsIndependentReportSettles(t *testing.T) {
	adapter := rpcNewAdapter()
	adapter.checkRelease = make(chan struct{})
	f := rpcRunning(t, nil, adapter)
	f.advance(60000)
	f.waitChecking()
	if err := f.handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*stdtime.Second, func() bool {
		_, _, active, _ := adapter.snapshot()
		return active == 0
	})
	f.settle()
	if got := f.clock.pending(); got != 0 {
		t.Fatalf("pending timers = %d", got)
	}
}

func TestReportsBoundsConcurrentSummariesQueuedByMultipleSessions(t *testing.T) {
	adapter := rpcNewAdapter()
	adapter.checkRelease = make(chan struct{})
	f := rpcRunning(t, map[string]any{"maxConcurrent": float64(1)}, adapter)
	others := []coreagent.Agent{}
	for _, id := range []string{"second", "third"} {
		agent := f.create(id).Agent
		f.followup(agent, "Check session recovery.")
		others = append(others, agent)
	}
	f.waitForMain(6)
	f.advance(60000)
	f.waitChecking()
	adapter.mu.Lock()
	release := adapter.checkRelease
	adapter.mu.Unlock()
	rpcClose(release)
	for _, agent := range others {
		f.waitRecords(RecordReport, 1, agent.Session())
	}
	_, checks, _, peak := adapter.snapshot()
	if peak != 1 || len(checks) != 3 {
		t.Fatalf("peak = %d, checks = %d", peak, len(checks))
	}
}
