// Port of DSH packages/experimental/timeline/tests/reports.spec.ts, lines
// 1–521 ("admits a waiting third Session…" through "repairs one overlong
// draft…"): background reports through a real AgentLoop with DSH's fixture
// adapter semantics (tests/fixture.ts `Adapter`) and fake timers.
//
// Go-only test glue: rpaClock replaces vitest fake timers. Session events keep
// wall-clock timestamps (the Session store has no clock seam), so each test
// rebases the virtual clock — and the minute ticks armed before the turn —
// onto the recorded turn start, which is where DSH's frozen Date.now puts both.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// --- virtual clock (vitest fake timers) ---

type rpaTimer struct {
	clock *rpaClock
	due   float64
	seq   int
	fire  func()
	done  bool
}

// rpaClock is a frozen virtual clock: time moves only through Rebase and
// Advance, and Advance fires due timers in due order with Date.now at each
// timer's deadline, as `vi.advanceTimersByTimeAsync` does.
type rpaClock struct {
	mu     sync.Mutex
	now    float64
	seq    int
	timers []*rpaTimer
}

func (c *rpaClock) Now() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rpaClock) AfterFunc(d stdtime.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	timer := &rpaTimer{clock: c, due: c.now + float64(d/stdtime.Millisecond), seq: c.seq, fire: f}
	c.timers = append(c.timers, timer)
	return timer
}

func (t *rpaTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.done {
		return false
	}
	t.done = true
	t.clock.timers = slices.DeleteFunc(t.clock.timers, func(item *rpaTimer) bool { return item == t })
	return true
}

// Rebase moves the clock and every pending timer forward together, as if they
// had been armed at the new instant.
func (c *rpaClock) Rebase(at float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at <= c.now {
		return
	}
	delta := at - c.now
	c.now = at
	for _, timer := range c.timers {
		timer.due += delta
	}
}

// Set jumps the clock without moving pending timers (vi.setSystemTime).
func (c *rpaClock) Set(at float64) {
	c.mu.Lock()
	c.now = at
	c.mu.Unlock()
}

// Advance fires every timer due within ms; settle (when non-nil) runs after
// each fired timer, standing in for the microtask drain between timers.
func (c *rpaClock) Advance(ms float64, settle func()) {
	c.mu.Lock()
	target := c.now + ms
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *rpaTimer
		for _, timer := range c.timers {
			if timer.due <= target && (next == nil || timer.due < next.due || (timer.due == next.due && timer.seq < next.seq)) {
				next = timer
			}
		}
		if next == nil {
			c.now = max(c.now, target)
			c.mu.Unlock()
			return
		}
		c.now = max(c.now, next.due)
		next.done = true
		c.timers = slices.DeleteFunc(c.timers, func(item *rpaTimer) bool { return item == next })
		c.mu.Unlock()
		next.fire()
		if settle != nil {
			settle()
		}
	}
}

// --- DSH fixture Adapter ---

type rpaCall struct {
	name string
	args any
}

// rpaAdapter is DSH tests/fixture.ts `Adapter`: agent-loop requests run the
// scripted main task (echo calls for `steps` steps, then one held request);
// every other request is an auxiliary check answered with `answer`.
type rpaAdapter struct {
	mu           sync.Mutex
	main         []*llm.GenerateOptions
	checks       []*llm.GenerateOptions
	answer       string
	answers      []string
	calls        int
	steps        int
	fail         bool
	active       int
	peak         int
	mainActions  map[int]func(*llm.GenerateOptions) []rpaCall
	counts       map[string]int
	ready        chan struct{}
	readyOnce    sync.Once
	release      chan struct{}
	releaseOnce  sync.Once
	checkStarted chan struct{}
	checkRelease chan struct{}
	// intercept runs first for every auxiliary check; a non-nil error fails it.
	intercept func(options *llm.GenerateOptions) error
}

const rpaSummary = `{"progress":["The session recovery fix is in place.","Next, check recovery after restart."],"uncertainties":[],"userActions":[]}`

func rpaNewAdapter() *rpaAdapter {
	return &rpaAdapter{
		answer: rpaSummary, calls: 1, steps: 1,
		mainActions: map[int]func(*llm.GenerateOptions) []rpaCall{}, counts: map[string]int{},
		ready: make(chan struct{}), release: make(chan struct{}), checkStarted: make(chan struct{}),
	}
}

func (a *rpaAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if !llm.IsAgentLoopRequest(options) {
			a.check(options, yield)
			return
		}
		a.mainStream(options, yield)
	}
}

func rpaSignalDone(signal context.Context) <-chan struct{} {
	if signal == nil {
		return nil
	}
	return signal.Done()
}

func (a *rpaAdapter) check(options *llm.GenerateOptions, yield func(llm.StreamChunk, error) bool) {
	a.mu.Lock()
	a.checks = append(a.checks, options)
	a.active++
	a.peak = max(a.peak, a.active)
	started, hold, intercept := a.checkStarted, a.checkRelease, a.intercept
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.active--
		a.mu.Unlock()
	}()
	select {
	case <-started:
	default:
		close(started)
	}
	if intercept != nil {
		if err := intercept(options); err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-rpaSignalDone(options.Signal):
		}
	}
	if options.Signal != nil && options.Signal.Err() != nil {
		yield(llm.StreamChunk{}, context.Cause(options.Signal))
		return
	}
	a.mu.Lock()
	fail := a.fail
	answer := a.answer
	if len(a.answers) > 0 {
		answer, a.answers = a.answers[0], a.answers[1:]
	}
	a.mu.Unlock()
	if fail {
		yield(llm.StreamChunk{}, errors.New("Fixture summary failure"))
		return
	}
	for _, chunk := range textChunksOf(answer) {
		if !yield(chunk, nil) {
			return
		}
	}
}

func (a *rpaAdapter) mainStream(options *llm.GenerateOptions, yield func(llm.StreamChunk, error) bool) {
	a.mu.Lock()
	a.main = append(a.main, options)
	id := options.SessionID
	step := a.counts[id]
	a.counts[id] = step + 1
	action := a.mainActions[step]
	calls, steps := a.calls, a.steps
	release := a.release
	a.mu.Unlock()
	if action != nil || (step < steps && calls > 0) {
		list := []rpaCall{}
		if action != nil {
			list = action(options)
		} else {
			for range calls {
				list = append(list, rpaCall{name: "echo", args: map[string]any{}})
			}
		}
		for index, call := range list {
			raw, _ := json.Marshal(call.args)
			block := llm.ToolCallBlock(llm.ToolCallID(id+"-"+itoa(step)+"-"+itoa(index)), call.name, string(raw))
			if !yield(llm.BlockEndChunk(index, block), nil) {
				return
			}
		}
		yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil), nil)
		return
	}
	a.readyOnce.Do(func() { close(a.ready) })
	select {
	case <-release:
	case <-rpaSignalDone(options.Signal):
	}
	if options.Signal != nil && options.Signal.Err() != nil {
		return
	}
	for _, chunk := range textChunksOf("Main task finished.") {
		if !yield(chunk, nil) {
			return
		}
	}
}

func (a *rpaAdapter) releaseMain() { a.releaseOnce.Do(func() { close(a.release) }) }

func (a *rpaAdapter) mainRequests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.main)
}

func (a *rpaAdapter) checkRequests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.checks)
}

func (a *rpaAdapter) set(update func(a *rpaAdapter)) {
	a.mu.Lock()
	update(a)
	a.mu.Unlock()
}

// --- host (DSH `setup`) ---

type rpaHost struct {
	*timelineFixture
	ad      *rpaAdapter
	harness *agentlooptestkit.Harness
	clock   *rpaClock
}

// rpaSetup composes the DSH fixture host: interval 60000 and rollups
// [5,12,24] unless overridden, a virtual clock installed before the turn.
func rpaSetup(t *testing.T, overrides map[string]any, adapter *rpaAdapter) *rpaHost {
	t.Helper()
	if adapter == nil {
		adapter = rpaNewAdapter()
	}
	config := map[string]any{"intervalMs": float64(60000)}
	for key, value := range overrides {
		config[key] = value
	}
	if _, ok := config["rollupFactors"]; !ok {
		if config["intervalMs"] == float64(86400000) {
			config["rollupFactors"] = []any{}
		} else {
			config["rollupFactors"] = []any{float64(5), float64(12), float64(24)}
		}
	}
	h := &rpaHost{
		timelineFixture: &timelineFixture{t: t, root: t.TempDir(), adapter: &timelineAdapter{}},
		ad:              adapter,
	}
	f := h.timelineFixture
	f.ctx = cordis.Root()
	t.Cleanup(func() {
		adapter.releaseMain()
		_ = f.ctx.DisposeAll()
	})
	if err := agentlooptestkit.MountDependencies(f.ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := f.ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": f.root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatalf("persistence: %v", err)
	}
	f.llm, _ = cordis.Get(f.ctx, llm.Key)
	f.tools, _ = cordis.Get(f.ctx, tools.Key)
	f.sessions, _ = cordis.Get(f.ctx, session.Key)
	if _, err := f.llm.RegisterAdapter(f.ctx, []string{"fixture"}, adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if _, err := f.tools.Register(f.ctx, delTool(t, "echo", "Read a fixture", func() string { return "Fixture read complete" })); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ctx.Plugin(&Plugin{}, config); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	harness, err := agentlooptestkit.MountHarness(f.ctx)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	h.harness = harness
	agent, err := harness.Create(session.SessionID("timeline-reports"), &coreagent.AgentOptions{
		Provider: "fixture", Model: "timeline",
	}, &session.SessionHeaderMeta{Cwd: f.root})
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	f.agent = agent
	h.clock = &rpaClock{now: float64(stdtime.Now().UnixMilli())}
	restore := SetClock(h.clock)
	t.Cleanup(restore)
	return h
}

// rpaRunning is DSH `running()`: start the turn, wait for its held request,
// and align the virtual clock with the recorded turn start.
func rpaRunning(t *testing.T, overrides map[string]any, adapter *rpaAdapter) *rpaHost {
	t.Helper()
	h := rpaSetup(t, overrides, adapter)
	h.start(h.agent)
	h.waitReady()
	h.alignToTurn()
	return h
}

func (h *rpaHost) start(agent coreagent.Agent) {
	h.t.Helper()
	if err := agent.Followup(userTextMessage("Fix session recovery.")); err != nil {
		h.t.Fatalf("followup: %v", err)
	}
}

func (h *rpaHost) waitReady() {
	h.t.Helper()
	select {
	case <-h.ad.ready:
	case <-stdtime.After(20 * stdtime.Second):
		h.t.Fatal("the main turn never reached its held request")
	}
}

func (h *rpaHost) alignToTurn() {
	h.t.Helper()
	open := h.state().Activity.Open
	if open == nil {
		h.t.Fatal("the turn has no recorded start")
	}
	h.clock.Rebase(*open)
}

// settle waits until no admitted report check is running.
func (h *rpaHost) settle() {
	h.t.Helper()
	scheduler := h.storage().reports
	deadline := stdtime.Now().Add(20 * stdtime.Second)
	for scheduler.busy() {
		if stdtime.Now().After(deadline) {
			h.t.Fatal("a report check did not settle")
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
}

// advance is `vi.advanceTimersByTimeAsync(ms)`.
func (h *rpaHost) advance(ms float64) { h.clock.Advance(ms, h.settle) }

// advanceHeld advances without waiting for checks held by the adapter.
func (h *rpaHost) advanceHeld(ms float64) { h.clock.Advance(ms, nil) }

func rpaRecordsOf(s *session.Session, recordType string) []session.PluginRecord {
	out := []session.PluginRecord{}
	for _, event := range s.Events() {
		if record, ok := session.PluginRecordOf(event); ok && string(record.Type) == recordType {
			out = append(out, record)
		}
	}
	return out
}

func (h *rpaHost) records(recordType string) []session.PluginRecord {
	return rpaRecordsOf(h.agent.Session(), recordType)
}

// waitRecords is the fixture's `waitRecords(type, count)`.
func (h *rpaHost) waitRecords(recordType string, count int) {
	h.t.Helper()
	deadline := stdtime.Now().Add(20 * stdtime.Second)
	for len(h.records(recordType)) < count {
		if stdtime.Now().After(deadline) {
			h.t.Fatalf("%s records = %d, want %d (reports=%d)", recordType, len(h.records(recordType)), count, len(h.view().Reports))
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	if _, err := h.sessions.Flush(context.Background(), h.agent.Session()); err != nil {
		h.t.Fatalf("flush: %v", err)
	}
	h.settle()
}

func (h *rpaHost) reports() []IntervalReport { return h.view().Reports }

func rpaLevels(reports []IntervalReport) []int {
	out := []int{}
	for _, report := range reports {
		out = append(out, report.Level)
	}
	return out
}

func rpaMessagesJSON(t *testing.T, options *llm.GenerateOptions) string {
	t.Helper()
	if options == nil {
		t.Fatal("missing request")
	}
	raw, err := json.Marshal(options.Messages)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func rpaLast[T any](items []T) T {
	var zero T
	if len(items) == 0 {
		return zero
	}
	return items[len(items)-1]
}

// setReportsEnabled updates the live setting and emits the loader update.
func (h *rpaHost) setReportsEnabled(value bool) {
	h.t.Helper()
	storage := h.storage()
	delSetVolatile(h.t, storage.config.input.ReportsEnabled, value)
	storage.ctx.Emit("loader/volatile-update", []any{[]any{"reportsEnabled"}})
}

func (h *rpaHost) waitFor(predicate func() bool) { waitFor(h.t, 20*stdtime.Second, predicate) }

// --- describe('background summaries through a real agent loop') ---

func TestReportsAdmitsAWaitingThirdSessionBeforeServingEarlierSessionsAgain(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.checkRelease = make(chan struct{})
	h := rpaSetup(t, map[string]any{"maxConcurrent": float64(1), "rollupFactors": []any{}}, adapter)
	agents := []coreagent.Agent{h.agent}
	ids := []string{string(h.agent.Session().ID())}
	h.start(h.agent)
	h.waitReady()
	for _, id := range []string{"second", "third"} {
		agent, err := h.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := agent.Followup(userTextMessage("Run work.")); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		agents = append(agents, agent)
		want := len(ids) * 2
		h.waitFor(func() bool { return len(adapter.mainRequests()) >= want })
	}
	// Every Session's turn is recorded; DSH's frozen Date.now places all of them at one instant.
	h.clock.Rebase(float64(stdtime.Now().UnixMilli()))
	h.advanceHeld(60000)
	<-adapter.checkStarted
	order := func() []int {
		out := []int{}
		for _, check := range adapter.checkRequests() {
			out = append(out, slices.Index(ids, check.SessionID)+1)
		}
		return out
	}
	for cycle := range 2 {
		current := agents[rpaLast(order())-1]
		if _, err := current.Session().Append(session.EventToolCall, session.ToolCallData{
			CallID: llm.ToolCallID("additional-" + itoa(cycle)), Name: "echo", Arguments: "{}",
		}, nil); err != nil {
			t.Fatal(err)
		}
		var latest *llm.GenerateOptions
		for _, options := range adapter.mainRequests() {
			if options.SessionID == string(current.Session().ID()) {
				latest = options
			}
		}
		// Admission without consumption, as DSH's unconsumed `llm.stream(...)`.
		_ = h.llm.Stream(latest)
		next := make(chan struct{})
		var previous chan struct{}
		adapter.set(func(a *rpaAdapter) {
			a.checkStarted = next
			previous = a.checkRelease
			a.checkRelease = make(chan struct{})
		})
		h.advanceHeld(61000)
		close(previous)
		select {
		case <-next:
		case <-stdtime.After(20 * stdtime.Second):
			t.Fatalf("no next check; order = %v", order())
		}
	}
	if got := order(); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("order = %v", got)
	}
	adapter.set(func(a *rpaAdapter) {
		close(a.checkRelease)
		a.checkRelease = nil
	})
}

func TestReportsDispatchesARollupOfDurableChildrenWhenTheConcurrentBaseRequestFails(t *testing.T) {
	for _, failure := range []string{"rejects", "times out"} {
		t.Run(failure, func(t *testing.T) {
			adapter := rpaNewAdapter()
			var rejectBase atomic.Bool
			var rejected atomic.Int32
			adapter.intercept = func(options *llm.GenerateOptions) error {
				if rejectBase.Load() && options.Purpose == ReportPurpose && len(options.Messages) > 1 {
					rejected.Add(1)
					if failure == "times out" {
						<-options.Signal.Done()
					}
					return errors.New("Fixture full-history input is too large")
				}
				return nil
			}
			h := rpaRunning(t, map[string]any{"rollupFactors": []any{float64(3)}, "timeoutMs": float64(50)}, adapter)
			h.advance(60000)
			h.waitRecords(RecordReport, 1)
			h.advance(60000)
			h.waitRecords(RecordReport, 2)
			if h.reports()[0].Source != "model" {
				t.Fatalf("first source = %q", h.reports()[0].Source)
			}
			request := rpaLast(adapter.mainRequests())
			if _, err := h.agent.Session().Append(session.EventToolCall, session.ToolCallData{
				CallID: "additional-base", Name: "echo", Arguments: "{}",
			}, nil); err != nil {
				t.Fatal(err)
			}
			rejectBase.Store(true)
			_ = h.llm.Stream(request)
			expire := func(count int32) {
				if failure == "times out" {
					h.advanceHeld(60000)
					h.waitFor(func() bool { return rejected.Load() >= count })
					h.advance(50)
				} else {
					h.advance(60000)
				}
			}
			expire(1)
			h.waitRecords(RecordFailure, 1)
			want := "Fixture full-history input is too large"
			if failure == "times out" {
				want = "Timeline summary timed out"
			}
			if view := h.view(); view.Error == nil || !strings.Contains(*view.Error, want) {
				t.Fatalf("error = %v", view.Error)
			}
			if got := rpaLevels(h.reports()); !slices.Equal(got, []int{0, 0, 1}) {
				t.Fatalf("levels = %v", got)
			}
			if got := len(rpaLast(adapter.checkRequests()).Messages); got != 1 {
				t.Fatalf("rollup messages = %d", got)
			}
			expire(2)
			h.waitRecords(RecordFailure, 2)
			if got := rpaLevels(h.reports()); !slices.Equal(got, []int{0, 0, 1}) {
				t.Fatalf("levels after retry = %v", got)
			}
			rejectBase.Store(false)
			h.advance(60000)
			h.waitRecords(RecordReport, 4)
			if rpaLast(h.reports()).Level != 0 {
				t.Fatalf("levels = %v", rpaLevels(h.reports()))
			}
		})
	}
}

func TestReportsSendsNoTimelineViewChangesDuringAQuietTurnWithALargeUnchangedPlan(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaSetup(t, map[string]any{"reportsEnabled": false}, adapter)
	s := h.agent.Session()
	now := h.clock.Now()
	tasks := []Task{}
	for index := range 200 {
		tasks = append(tasks, Task{
			ID: "review-" + itoa(index), Title: "Review " + itoa(index), Status: "pending", Done: [2]float64{0, 1},
			TimeShare: 1, Mode: "serial", Details: strings.Repeat("x", 3000), CreatedAt: now, UpdatedAt: now, History: []TaskRevision{},
		})
	}
	tree := Tree{ID: "plan", Title: "Review many changes", Tasks: tasks, CreatedAt: now}
	registry, _ := cordis.Get(h.ctx, sessionprojection.Key)
	var mu sync.Mutex
	changes := []sessionprojection.ProjectionChange{}
	off, err := registry.OnEventChanged(h.ctx, func(current *session.Session, updates []sessionprojection.ProjectionChange, _ session.SessionSeq) {
		if current != s {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, update := range updates {
			if update.Key == ProjectionKey {
				changes = append(changes, update)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer off()
	if err := h.storage().Append(s, RecordTree, func(*TimelineState) (any, error) {
		return TreeRecord{Version: 1, SessionID: string(s.ID()), CallID: "large-plan", Tree: tree}, nil
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	planned := len(changes)
	changes = changes[:0]
	mu.Unlock()
	if planned == 0 {
		t.Fatal("the plan write produced no Timeline view change")
	}
	h.start(h.agent)
	h.waitReady()
	adapter.releaseMain()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	if err := h.agent.WhenIdle(c); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changes) != 0 {
		t.Fatalf("timeline view changes = %d", len(changes))
	}
	if open := h.state().Activity.Open; open != nil {
		t.Fatalf("open = %v", *open)
	}
}

func TestReportsUsesTheNewlySelectedProviderForADueRollupWhenWorkResumes(t *testing.T) {
	h := rpaSetup(t, map[string]any{"rollupFactors": []any{float64(2)}}, nil)
	replacement := rpaNewAdapter()
	replacement.calls = 0
	t.Cleanup(replacement.releaseMain)
	if _, err := h.llm.RegisterAdapter(h.ctx, []string{"replacement"}, replacement); err != nil {
		t.Fatal(err)
	}
	h.start(h.agent)
	h.waitReady()
	h.alignToTurn()
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	h.ad.releaseMain()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	if err := h.agent.WhenIdle(c); err != nil {
		t.Fatal(err)
	}
	h.advance(120000)
	if err := h.agent.Model().Select(coreagent.ModelSelection{Provider: "replacement", Model: "timeline-new"}); err != nil {
		t.Fatal(err)
	}
	admitted := make(chan struct{})
	var admittedOnce sync.Once
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	disposer, err := coreagent.OnWaterfallWithOptions(h.agent.Ctx(), coreagent.EventRequest, cordis.EventOptions{Prepend: true},
		func(c context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
			admittedOnce.Do(func() { close(admitted) })
			select {
			case <-release:
			case <-c.Done():
			}
			return next()
		})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	h.start(h.agent)
	select {
	case <-admitted:
	case <-stdtime.After(20 * stdtime.Second):
		t.Fatal("the resumed turn never reached admission")
	}
	h.waitRecords(RecordReport, 3)
	provider := ""
	for _, check := range append(h.ad.checkRequests(), replacement.checkRequests()...) {
		if strings.Contains(rpaMessagesJSON(t, check), "Combine these completed child reports") {
			provider = check.Provider
			break
		}
	}
	if provider != "replacement" {
		t.Fatalf("rollup provider = %q", provider)
	}
	releaseOnce.Do(func() { close(release) })
}

func TestReportsDefersDispatchWhenSessionPersistenceCannotAcknowledgeTheInterval(t *testing.T) {
	h := rpaRunning(t, nil, nil)
	storage := h.storage()
	var once atomic.Bool
	storage.flushHook = func(s *session.Session) (bool, error) {
		if once.CompareAndSwap(false, true) {
			return false, nil
		}
		return h.sessions.Flush(context.Background(), s)
	}
	h.advance(60000)
	h.waitRecords(RecordFailure, 1)
	if view := h.view(); view.Error == nil || !strings.Contains(*view.Error, "durable session persistence") {
		t.Fatalf("error = %v", view.Error)
	}
	if len(h.ad.checkRequests()) != 0 || len(h.reports()) != 0 {
		t.Fatalf("checks = %d reports = %d", len(h.ad.checkRequests()), len(h.reports()))
	}
}

func TestReportsKeepsTheTurnAliveIfNeitherAReportRequestNorItsFailureCanBeSaved(t *testing.T) {
	h := rpaRunning(t, nil, nil)
	storage := h.storage()
	var calls atomic.Int32
	failed := make(chan string, 1)
	storage.appendHook = func(s *session.Session, recordType string, change func(*TimelineState) (any, error)) error {
		switch calls.Add(1) {
		case 1:
			return errors.New("Report storage unavailable")
		case 2:
			data, err := change(storage.StateOf(s))
			message := ""
			if record, ok := data.(FailureRecord); ok && err == nil {
				message = record.Message
			}
			failed <- message
			return errors.New("Failure storage unavailable")
		}
		return storage.append(s, recordType, change)
	}
	h.advance(60000)
	select {
	case message := <-failed:
		if message != "Report storage unavailable" {
			t.Fatalf("failure message = %q", message)
		}
	case <-stdtime.After(20 * stdtime.Second):
		t.Fatal("the failure was never saved")
	}
	h.settle()
	if got := calls.Load(); got != 2 {
		t.Fatalf("append calls = %d", got)
	}
	if len(h.ad.checkRequests()) != 0 || len(h.reports()) != 0 {
		t.Fatalf("checks = %d reports = %d", len(h.ad.checkRequests()), len(h.reports()))
	}
	if status := h.agent.Status(); status != coreagent.StatusRunning {
		t.Fatalf("status = %v", status)
	}
}

func TestReportsKeepsTaskTrackingAvailableWhenReportsAreDisabledAtStartup(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.mainActions[0] = func(*llm.GenerateOptions) []rpaCall {
		return []rpaCall{{name: ToolTree, args: map[string]any{"action": "start", "title": "Fix session recovery"}}}
	}
	h := rpaRunning(t, map[string]any{"reportsEnabled": false}, adapter)
	h.advance(15 * 60000)
	trees := h.view().Trees
	if len(trees) != 1 || trees[0].Title != "Fix session recovery" {
		t.Fatalf("trees = %#v", trees)
	}
	if len(h.reports()) != 0 || len(adapter.checkRequests()) != 0 {
		t.Fatalf("reports = %d checks = %d", len(h.reports()), len(adapter.checkRequests()))
	}
}

func TestReportsKeepsSavedReportsAndResumesBaseReportsAndRollupsAfterEnabling(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaRunning(t, map[string]any{"rollupFactors": []any{float64(2)}}, adapter)
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	saved := stringify(h.reports()[0])
	h.setReportsEnabled(false)
	h.advance(120000)
	if len(h.reports()) != 1 || stringify(h.reports()[0]) != saved {
		t.Fatalf("reports while disabled = %d", len(h.reports()))
	}
	h.setReportsEnabled(true)
	h.waitRecords(RecordReport, 3)
	if got := stringify(h.reports()[0]); got != saved {
		t.Fatalf("saved report changed: %s", got)
	}
	if got := rpaLevels(h.reports()); !slices.Equal(got, []int{0, 0, 1}) {
		t.Fatalf("levels = %v", got)
	}
	if len(adapter.checkRequests()) != 0 {
		t.Fatalf("checks = %d", len(adapter.checkRequests()))
	}
}

func TestReportsCancelsAnInFlightReportWithoutRecordingAFailureOrStoppingTheTurn(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.checkRelease = make(chan struct{})
	h := rpaRunning(t, nil, adapter)
	h.advanceHeld(60000)
	select {
	case <-adapter.checkStarted:
	case <-stdtime.After(20 * stdtime.Second):
		t.Fatal("no check started")
	}
	h.setReportsEnabled(false)
	h.advance(120000)
	h.settle()
	h.waitFor(func() bool {
		adapter.mu.Lock()
		defer adapter.mu.Unlock()
		return adapter.active == 0
	})
	checks := adapter.checkRequests()
	if len(checks) != 1 || checks[0].Signal.Err() == nil {
		t.Fatalf("checks = %d", len(checks))
	}
	if len(h.reports()) != 0 || h.view().Error != nil {
		t.Fatalf("reports = %d error = %v", len(h.reports()), h.view().Error)
	}
	if len(h.records(RecordFailure)) != 0 {
		t.Fatal("a failure was recorded")
	}
	if status := h.agent.Status(); status != coreagent.StatusRunning {
		t.Fatalf("status = %v", status)
	}
}

// DSH idles the Session for 143 virtual hours before the turn. Session event
// timestamps follow the wall clock here, so the idle gap is a real pause
// between creation and the turn; the assertion is the same — the first
// zero-tool interval starts at the turn, not at Session creation.
func TestReportsStartsTheFirstZeroToolIntervalAtTheTurnThatResumesALongIdleSession(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaSetup(t, map[string]any{"intervalMs": float64(900000), "rollupFactors": []any{float64(4), float64(4)}}, adapter)
	created := float64(h.agent.Session().Header().CreatedAt)
	stdtime.Sleep(20 * stdtime.Millisecond)
	h.start(h.agent)
	h.waitReady()
	h.alignToTurn()
	start := h.clock.Now()
	if start <= created {
		t.Fatalf("turn start %v is not after creation %v", start, created)
	}
	h.advance(899999)
	if len(h.reports()) != 0 {
		t.Fatalf("early reports = %#v", h.reports())
	}
	h.advance(1)
	h.waitRecords(RecordReport, 1)
	reports := h.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d", len(reports))
	}
	report := reports[0]
	if report.Start != start || report.End != start+900000 || report.Source != "no-activity" {
		t.Fatalf("report = %v..%v %s (start %v)", report.Start, report.End, report.Source, start)
	}
	if report.Ranges == nil || !slices.Equal(*report.Ranges, []TimeRange{{start, start + 900000}}) {
		t.Fatalf("ranges = %v", report.Ranges)
	}
	if report.WorkMs == nil || *report.WorkMs != 900000 {
		t.Fatalf("workMs = %v", report.WorkMs)
	}
	if len(adapter.checkRequests()) != 0 {
		t.Fatal("a model query ran")
	}
}

func TestReportsUsesFixedNoActivityTextWithoutAModelQuery(t *testing.T) {
	for _, language := range OutputLanguages {
		t.Run(language, func(t *testing.T) {
			adapter := rpaNewAdapter()
			adapter.calls = 0
			h := rpaRunning(t, map[string]any{"language": language}, adapter)
			h.advance(60000)
			h.waitRecords(RecordReport, 1)
			if got := h.reports()[0].Summary.Progress; !slices.Equal(got, []string{languageText[language].NoActivity}) {
				t.Fatalf("progress = %v", got)
			}
			if len(adapter.checkRequests()) != 0 {
				t.Fatal("a model query ran")
			}
		})
	}
}

// DSH provides a fake `settings` service; the Go settings service is a
// concrete type, so the app language arrives through the owner Client's
// locale — the next source the live language reads.
func TestReportsWritesNoActivityTextInTheAppLanguageWhenFollowingTheChat(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaRunning(t, map[string]any{"language": "chat"}, adapter)
	h.storage().setBrowserLanguage("ja")
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	if got := h.reports()[0].Summary.Progress; !slices.Equal(got, []string{languageText["ja"].NoActivity}) {
		t.Fatalf("progress = %v", got)
	}
	if len(adapter.checkRequests()) != 0 {
		t.Fatal("a model query ran")
	}
}

// DSH imports a second copy of the LLM module to build a request its
// agent-loop marker does not recognize. Go has one module instance; a fresh
// GenerateOptions value is likewise unmarked, so Timeline must identify the
// main request through Agent admission (the turn signal) alone.
func TestReportsIdentifiesIndependentRuntimeMainRequestsThroughAgentAdmission(t *testing.T) {
	for _, main := range []bool{true, false} {
		name := "main=false"
		if main {
			name = "main=true"
		}
		t.Run(name, func(t *testing.T) {
			h := rpaRunning(t, nil, nil)
			previous := rpaLast(h.ad.mainRequests())
			if previous == nil || previous.Signal == nil {
				t.Fatal("The main request signal is missing")
			}
			request := *previous
			if !main {
				request.Signal = context.Background()
			}
			request.Messages = []llm.Message{llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("Independent runtime checkpoint.")}, llm.MessageSource{Kind: "user"})}
			if llm.IsAgentLoopRequest(&request) {
				t.Fatal("the independent request is marked as an agent-loop request")
			}
			for range h.llm.Stream(&request) {
			}
			h.advance(60000)
			h.waitRecords(RecordReport, 1)
			input := rpaMessagesJSON(t, rpaLast(h.ad.checkRequests()))
			if main {
				if !strings.Contains(input, "Independent runtime checkpoint.") {
					t.Fatalf("input = %s", input)
				}
			} else if strings.Contains(input, "Independent runtime checkpoint.") || !strings.Contains(input, "Fix session recovery.") {
				t.Fatalf("input = %s", input)
			}
		})
	}
}

func TestReportsExcludesAuxiliaryRequestsEvenWhenTheyShareTheAdmittedTurnSignal(t *testing.T) {
	for _, purpose := range []string{"compaction", "session-title"} {
		t.Run(purpose, func(t *testing.T) {
			h := rpaRunning(t, nil, nil)
			previous := rpaLast(h.ad.mainRequests())
			if previous == nil || previous.Signal == nil {
				t.Fatal("The main request signal is missing")
			}
			request := *previous
			request.Purpose = purpose
			request.Messages = []llm.Message{userMessageWithoutID("Auxiliary context, not the user task.")}
			for range h.llm.Stream(&request) {
			}
			h.advance(60000)
			h.waitRecords(RecordReport, 1)
			input := rpaMessagesJSON(t, rpaLast(h.ad.checkRequests()))
			if strings.Contains(input, "Auxiliary context, not the user task.") || !strings.Contains(input, "Fix session recovery.") {
				t.Fatalf("input = %s", input)
			}
		})
	}
}

func TestReportsIgnoresAnAlreadyCancelledMainRequestAndKeepsThePreviousReportContext(t *testing.T) {
	h := rpaRunning(t, nil, nil)
	cancelled, cancel := context.WithCancel(context.Background())
	if _, err := coreagent.Waterfall(coreagent.AgentEvents(h.agent.Ctx(), h.agent, nil), cancelled, coreagent.EventRequest,
		coreagent.RequestPayload{Turn: 0, Step: 2},
		func(context.Context) (llm.LlmCallConfig, error) {
			return llm.LlmCallConfig{Provider: "fixture", Model: "timeline"}, nil
		}); err != nil {
		t.Fatal(err)
	}
	cancel()
	for range h.llm.Stream(&llm.GenerateOptions{
		Provider: "fixture", Model: "timeline", SessionID: string(h.agent.Session().ID()), Signal: cancelled,
		Messages: []llm.Message{userMessageWithoutID("Cancelled context")},
	}) {
	}
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	input := rpaMessagesJSON(t, rpaLast(h.ad.checkRequests()))
	if !strings.Contains(input, "Fix session recovery.") || strings.Contains(input, "Cancelled context") {
		t.Fatalf("input = %s", input)
	}
}

func TestReportsRecordsTheRequestBeforeDispatchAndDoesNotSendItWhenPersistenceFails(t *testing.T) {
	h := rpaRunning(t, nil, nil)
	storage := h.storage()
	var once atomic.Bool
	storage.appendHook = func(s *session.Session, recordType string, change func(*TimelineState) (any, error)) error {
		if once.CompareAndSwap(false, true) {
			return errors.New("Cannot save request")
		}
		return storage.append(s, recordType, change)
	}
	h.advance(60000)
	h.waitRecords(RecordFailure, 1)
	if len(h.ad.checkRequests()) != 0 {
		t.Fatalf("checks = %d", len(h.ad.checkRequests()))
	}
	if status := h.agent.Status(); status != coreagent.StatusRunning {
		t.Fatalf("status = %v", status)
	}
}

func TestReportsAppliesElapsedThresholdsToCompleteNonMultiplePeriodsWithoutReusingChildren(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaRunning(t, map[string]any{"intervalMs": float64(600000), "rollupFactors": []any{2.5, 2.4}}, adapter)
	previous := 0
	for _, step := range [][2]int{{10, 1}, {20, 2}, {25, 3}, {30, 4}, {40, 5}, {50, 7}, {60, 9}} {
		h.advance(float64((step[0] - previous) * 60000))
		h.waitRecords(RecordReport, step[1])
		previous = step[0]
	}
	reports := h.reports()
	middle := []IntervalReport{}
	for _, report := range reports {
		if report.Level == 1 {
			middle = append(middle, report)
		}
	}
	if len(middle) != 2 || *middle[0].WorkMs != 1200000 || *middle[1].WorkMs != 1800000 {
		t.Fatalf("middle = %#v", middle)
	}
	if len(middle[0].Children) != 2 || len(middle[1].Children) != 3 {
		t.Fatalf("children = %v / %v", middle[0].Children, middle[1].Children)
	}
	if *middle[1].CreatedAt-*middle[0].CreatedAt != 1500000 {
		t.Fatalf("created = %v / %v", *middle[0].CreatedAt, *middle[1].CreatedAt)
	}
	unique := map[string]bool{}
	for _, report := range middle {
		for _, child := range report.Children {
			unique[child] = true
		}
	}
	if len(unique) != 5 {
		t.Fatalf("children reused: %v", unique)
	}
	last := rpaLast(reports)
	if last.Level != 2 || last.WorkMs == nil || *last.WorkMs != 3000000 ||
		!slices.Equal(last.Children, []string{middle[0].ID, middle[1].ID}) {
		t.Fatalf("top = %#v", last)
	}
	if last.Ranges == nil || !slices.Equal(*last.Ranges, []TimeRange{{(*reports[0].Ranges)[0][0], middle[1].End}}) {
		t.Fatalf("top ranges = %v", last.Ranges)
	}
}

func TestReportsAddsEveryLevelPromptToTheGlobalInstructionsIncludingTheFirstLevel(t *testing.T) {
	h := rpaRunning(t, map[string]any{
		"summaryPrompt": "Global stable instructions.",
		"levelPrompts":  []any{"First-level emphasis.", "Higher-level emphasis."},
		"rollupFactors": []any{float64(2)},
	}, nil)
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	h.advance(60000)
	h.waitRecords(RecordReport, 3)
	checks := h.ad.checkRequests()
	if len(checks) < 2 {
		t.Fatalf("checks = %d", len(checks))
	}
	first, second := rpaMessagesJSON(t, checks[0]), rpaMessagesJSON(t, checks[1])
	if !containsAll(first, "Global stable instructions.", "First-level emphasis.") {
		t.Fatalf("base question = %s", first)
	}
	if !containsAll(second, "Global stable instructions.", "Higher-level emphasis.") || strings.Contains(second, "Fix session recovery.") {
		t.Fatalf("rollup question = %s", second)
	}
}

func TestReportsUses15MinuteReportsAnd1Hour4HourRollupsWhileRetainingTheOneMinuteFloor(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaRunning(t, map[string]any{"intervalMs": float64(900000), "rollupFactors": []any{float64(4), float64(4)}}, adapter)
	h.advance(899999)
	if len(h.reports()) != 0 {
		t.Fatalf("early reports = %d", len(h.reports()))
	}
	h.advance(1)
	h.waitRecords(RecordReport, 1)
	for index := 2; index <= 16; index++ {
		h.advance(900000)
		want := index + index/4
		if index == 16 {
			want++
		}
		h.waitRecords(RecordReport, want)
	}
	counts := map[int]int{}
	for _, report := range h.reports() {
		counts[report.Level]++
	}
	if counts[0] != 16 || counts[1] != 4 {
		t.Fatalf("levels = %v", counts)
	}
	if last := rpaLast(h.reports()); last.Level != 2 || last.Source != "no-activity" {
		t.Fatalf("top = %#v", last)
	}
	if len(adapter.checkRequests()) != 0 {
		t.Fatal("a model query ran")
	}
}

func TestReportsUsesTheSyncedAppLanguageInTheTaskPromptAndZeroActivitySummaries(t *testing.T) {
	adapter := rpaNewAdapter()
	adapter.calls = 0
	h := rpaRunning(t, map[string]any{"language": "zh-CN"}, adapter)
	planning, _ := delSection(delAssemble(h.timelineFixture, h.agent, nil), "timeline:planning")
	if !strings.Contains(planning, "discussion replies in 简体中文. Follow the user's language instructions for all other work and conversation.") {
		t.Fatalf("planning = %s", planning)
	}
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	if got := h.reports()[0].Summary.Progress; !slices.Equal(got, []string{"无活动。"}) {
		t.Fatalf("progress = %v", got)
	}
	delSetVolatile(t, h.storage().config.input.Language, "en")
	h.advance(60000)
	h.waitRecords(RecordReport, 2)
	if got := h.reports()[1].Summary.Progress; !slices.Equal(got, []string{"No activity."}) {
		t.Fatalf("progress = %v", got)
	}
}

func TestReportsRepairsOneOverlongDraftWithoutRepeatingTheConversationOrConsumingAnotherInterval(t *testing.T) {
	adapter := rpaNewAdapter()
	oversized, _ := json.Marshal(map[string]any{
		"progress":      []string{strings.Repeat("This deliberately oversized report repeats the same review observation without adding evidence. ", 4)},
		"uncertainties": []string{}, "userActions": []string{},
	})
	adapter.answers = []string{string(oversized)}
	h := rpaRunning(t, nil, adapter)
	h.advance(60000)
	h.waitRecords(RecordReport, 1)
	if got := stringify(h.reports()[0].Summary); got != rpaSummary {
		t.Fatalf("summary = %s", got)
	}
	checks := adapter.checkRequests()
	if len(checks) != 2 {
		t.Fatalf("checks = %d", len(checks))
	}
	if repair := rpaMessagesJSON(t, checks[1]); !strings.Contains(repair, "Repair the draft") || strings.Contains(repair, "Fix session recovery.") {
		t.Fatalf("repair = %s", repair)
	}
	if len(h.records(RecordRequest)) != 2 || len(h.records(RecordFailure)) != 0 {
		t.Fatalf("requests = %d failures = %d", len(h.records(RecordRequest)), len(h.records(RecordFailure)))
	}
}
