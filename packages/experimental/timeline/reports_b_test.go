// Port of DSH packages/experimental/timeline/tests/reports.spec.ts, lines
// 522–1012 ('waits for a backward wall clock …' through 'retries a failed
// rollup before another base report is due'), over the real AgentLoop with a
// port of the spec's fixture Adapter (tests/fixture.ts).
//
// Fake timers: DSH freezes Date and setTimeout with vitest. rpbClock is a
// frozen manual clock installed both as the Timeline clock and (through a
// test-only linkname) as the Session event clock, so event times, report
// boundaries and timers agree exactly as under vitest. advance fires due
// timers in order and lets each admitted check settle before the next timer
// (vitest's advanceTimersByTimeAsync awaits the microtasks in between).

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	stdtime "time"
	_ "unsafe" // go:linkname

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// rpbSessionNow is the Session package's event clock (Date.now in DSH, which
// vitest fakes together with setTimeout).
//
//go:linkname rpbSessionNow github.com/zeokeel/zeokeel/packages/core/session.nowMillis
var rpbSessionNow func() int64

// rpbSummary is the fixture's default report answer (tests/fixture.ts summary).
var rpbSummary = Summary{
	Progress:      []string{"The session recovery fix is in place.", "Next, check recovery after restart."},
	Uncertainties: []string{},
	UserActions:   []string{},
}

// ---- frozen clock ----

type rpbClock struct {
	mu     sync.Mutex
	now    float64
	seq    int
	timers []*rpbTimer
}

type rpbTimer struct {
	clock *rpbClock
	due   float64
	seq   int
	fire  func()
	done  bool
}

func (c *rpbClock) Now() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rpbClock) AfterFunc(d stdtime.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	timer := &rpbTimer{clock: c, due: c.now + float64(d/stdtime.Millisecond), seq: c.seq, fire: f}
	c.timers = append(c.timers, timer)
	return timer
}

func (t *rpbTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.done {
		return false
	}
	t.done = true
	t.clock.timers = slices.DeleteFunc(t.clock.timers, func(item *rpbTimer) bool { return item == t })
	return true
}

// setSystemTime moves Date without changing pending timer delays (vitest
// setSystemTime).
func (c *rpbClock) setSystemTime(value float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delta := value - c.now
	c.now = value
	for _, timer := range c.timers {
		timer.due += delta
	}
}

// ---- fixture adapter (tests/fixture.ts Adapter) ----

type rpbGate struct {
	ch   chan struct{}
	once sync.Once
}

func newRpbGate() *rpbGate { return &rpbGate{ch: make(chan struct{})} }
func (g *rpbGate) open()   { g.once.Do(func() { close(g.ch) }) }
func (g *rpbGate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.ch:
	case <-stdtime.After(10 * stdtime.Second):
		t.Fatal("gate did not open")
	}
}

type rpbCall struct{ name, arguments string }

type rpbAdapter struct {
	mu           sync.Mutex
	main         []*llm.GenerateOptions
	checks       []*llm.GenerateOptions
	ready        *rpbGate
	release      *rpbGate
	checkStarted *rpbGate
	checkRelease *rpbGate
	answer       string
	answers      []string
	tinyDeltas   bool
	calls        int
	steps        int
	fail         bool
	active       int
	peak         int
	reasoning    *llm.LlmModelReasoningInfo
	mainActions  map[int]func(*llm.GenerateOptions) []rpbCall
	counts       map[string]int
}

func newRpbAdapter() *rpbAdapter {
	return &rpbAdapter{
		ready: newRpbGate(), release: newRpbGate(), checkStarted: newRpbGate(),
		answer: stringify(rpbSummary), calls: 1, steps: 1,
		mainActions: map[int]func(*llm.GenerateOptions) []rpbCall{}, counts: map[string]int{},
	}
}

func (a *rpbAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return llm.LlmResolvedModelInfo{
		LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}, Reasoning: a.reasoning,
	}, nil
}

func (a *rpbAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	if !llm.IsAgentLoopRequest(options) {
		return a.check(options)
	}
	a.mu.Lock()
	a.main = append(a.main, options)
	id := options.SessionID
	step := a.counts[id]
	a.counts[id] = step + 1
	action := a.mainActions[step]
	if action != nil || (step < a.steps && a.calls > 0) {
		var calls []rpbCall
		if action != nil {
			calls = action(options)
		} else {
			for range a.calls {
				calls = append(calls, rpbCall{"echo", "{}"})
			}
		}
		a.mu.Unlock()
		chunks := []llm.StreamChunk{}
		for index, call := range calls {
			chunks = append(chunks, llm.BlockEndChunk(index,
				llm.ToolCallBlock(llm.ToolCallID(fmt.Sprintf("%s-%d-%d", id, step, index)), call.name, call.arguments)))
		}
		chunks = append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil))
		return llm.ChunksOf(chunks...)
	}
	ready, release := a.ready, a.release
	a.mu.Unlock()
	return func(yield func(llm.StreamChunk, error) bool) {
		ready.open()
		select {
		case <-release.ch:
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

func (a *rpbAdapter) check(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.checks = append(a.checks, options)
		a.active++
		a.peak = max(a.peak, a.active)
		started, hold := a.checkStarted, a.checkRelease
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.active--
			a.mu.Unlock()
		}()
		started.open()
		if hold != nil {
			select {
			case <-hold.ch:
			case <-options.Signal.Done():
			}
		}
		if options.Signal.Err() != nil {
			yield(llm.StreamChunk{}, context.Cause(options.Signal))
			return
		}
		a.mu.Lock()
		fail, tiny := a.fail, a.tinyDeltas
		answer := a.answer
		if len(a.answers) > 0 {
			answer, a.answers = a.answers[0], a.answers[1:]
		}
		a.mu.Unlock()
		if fail {
			yield(llm.StreamChunk{}, errors.New("Fixture summary failure"))
			return
		}
		chunks := []llm.StreamChunk{}
		if tiny {
			chunks = append(chunks, llm.BlockStartChunk(0, llm.BlockText))
			for _, r := range answer {
				chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
			}
		}
		chunks = append(chunks, textChunksOf(answer)...)
		for _, chunk := range chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (a *rpbAdapter) mains() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.main)
}

func (a *rpbAdapter) checksOf() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.checks)
}

func (a *rpbAdapter) set(change func(a *rpbAdapter)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(a)
}

// rearm replaces the main-turn gates (`adapter.release = …; adapter.ready = …`).
func (a *rpbAdapter) rearm() {
	a.set(func(a *rpbAdapter) { a.ready, a.release = newRpbGate(), newRpbGate() })
}

// ---- fixture ----

type rpbFixture struct {
	*timelineFixture
	clock      *rpbClock
	ra         *rpbAdapter
	mu         sync.Mutex
	schedulers []*reportScheduler
}

// rpbSetup composes the host (tests/fixture.ts setup) with the frozen clock.
func rpbSetup(t *testing.T, config map[string]any, adapter *rpbAdapter) *rpbFixture {
	t.Helper()
	if adapter == nil {
		adapter = newRpbAdapter()
	}
	// The frozen clock starts after the Session header's real creation time,
	// as vitest's fake Date starts after setup created the Session.
	f := &rpbFixture{clock: &rpbClock{now: float64(stdtime.Now().UnixMilli()) + 2000}, ra: adapter}
	restoreClock := SetClock(f.clock)
	savedNow, savedHook := rpbSessionNow, reportSchedulerHook
	rpbSessionNow = func() int64 { return int64(f.clock.Now()) }
	reportSchedulerHook = func(r *reportScheduler) {
		f.mu.Lock()
		f.schedulers = append(f.schedulers, r)
		f.mu.Unlock()
	}
	// Registered first, so it runs after the host is disposed.
	t.Cleanup(func() {
		adapter.mu.Lock()
		release, hold := adapter.release, adapter.checkRelease
		adapter.mu.Unlock()
		release.open()
		if hold != nil {
			hold.open()
		}
		restoreClock()
		rpbSessionNow, reportSchedulerHook = savedNow, savedHook
	})
	tf := &timelineFixture{t: t, root: t.TempDir(), adapter: &timelineAdapter{}}
	f.timelineFixture = tf
	tf.ctx = cordis.Root()
	t.Cleanup(func() {
		adapter.mu.Lock()
		release, hold := adapter.release, adapter.checkRelease
		adapter.mu.Unlock()
		release.open()
		if hold != nil {
			hold.open()
		}
		_ = tf.ctx.DisposeAll()
	})
	if err := agentlooptestkit.MountDependencies(tf.ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := tf.ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": tf.root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatalf("persistence: %v", err)
	}
	tf.llm, _ = cordis.Get(tf.ctx, llm.Key)
	tf.tools, _ = cordis.Get(tf.ctx, tools.Key)
	tf.sessions, _ = cordis.Get(tf.ctx, session.Key)
	if _, err := tf.llm.RegisterAdapter(tf.ctx, []string{"fixture"}, adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if _, err := tf.tools.Register(tf.ctx, delTool(t, "echo", "Read a fixture", func() string { return "Fixture read complete" })); err != nil {
		t.Fatal(err)
	}
	// Scheduler tests deliberately use the minimum interval.
	settings := map[string]any{"intervalMs": float64(60000)}
	if interval, ok := config["intervalMs"]; !ok || interval != float64(86400000) {
		settings["rollupFactors"] = []any{float64(5), float64(12), float64(24)}
	} else {
		settings["rollupFactors"] = []any{}
	}
	for key, value := range config {
		settings[key] = value
	}
	if _, err := tf.ctx.Plugin(&Plugin{}, settings); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	harness, err := agentlooptestkit.MountHarness(tf.ctx)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	agent, err := harness.Create(session.SessionID(fmt.Sprintf("timeline-%d", stdtime.Now().UnixNano())),
		&coreagent.AgentOptions{Provider: "fixture", Model: "timeline"}, &session.SessionHeaderMeta{Cwd: tf.root})
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	tf.agent = agent
	return f
}

// rpbRunning is the spec's `running`: a started turn held at its next request.
func rpbRunning(t *testing.T, config map[string]any, adapter *rpbAdapter) *rpbFixture {
	t.Helper()
	f := rpbSetup(t, config, adapter)
	f.start()
	f.readyWait()
	return f
}

func (f *rpbFixture) start() {
	f.t.Helper()
	if err := f.agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Fix session recovery.")},
		llm.MessageSource{Kind: "user"})); err != nil {
		f.t.Fatalf("followup: %v", err)
	}
}

func (f *rpbFixture) readyWait() {
	f.t.Helper()
	f.ra.mu.Lock()
	ready := f.ra.ready
	f.ra.mu.Unlock()
	ready.wait(f.t)
}

func (f *rpbFixture) releaseMain() {
	f.ra.mu.Lock()
	release := f.ra.release
	f.ra.mu.Unlock()
	release.open()
}

// held reports whether a report request is parked on the test's checkRelease.
func (a *rpbAdapter) held() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active == 0 || a.checkRelease == nil {
		return false
	}
	select {
	case <-a.checkRelease.ch:
		return false
	default:
		return true
	}
}

// settle waits until no admitted report check is running; a check the test
// holds on checkRelease stays running.
func (f *rpbFixture) settle() {
	deadline := stdtime.Now().Add(20 * stdtime.Second)
	for stdtime.Now().Before(deadline) {
		if f.ra.held() {
			return
		}
		f.mu.Lock()
		schedulers := slices.Clone(f.schedulers)
		f.mu.Unlock()
		if !slices.ContainsFunc(schedulers, (*reportScheduler).busy) {
			stdtime.Sleep(3 * stdtime.Millisecond)
			if !slices.ContainsFunc(schedulers, (*reportScheduler).busy) {
				return
			}
		}
		stdtime.Sleep(time1ms)
	}
}

const time1ms = stdtime.Millisecond

// advance is vitest advanceTimersByTimeAsync.
func (f *rpbFixture) advance(ms float64) {
	c := f.clock
	c.mu.Lock()
	target := c.now + ms
	c.mu.Unlock()
	for {
		f.settle()
		c.mu.Lock()
		var next *rpbTimer
		for _, timer := range c.timers {
			if !timer.done && timer.due <= target && (next == nil || timer.due < next.due || (timer.due == next.due && timer.seq < next.seq)) {
				next = timer
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			f.settle()
			return
		}
		c.now = max(c.now, next.due)
		next.done = true
		c.timers = slices.DeleteFunc(c.timers, func(item *rpbTimer) bool { return item == next })
		c.mu.Unlock()
		next.fire()
	}
}

func (f *rpbFixture) now() float64 { return f.clock.Now() }

// records lists the Session's Timeline records.
func (f *rpbFixture) records(recordType string) []session.PluginRecord {
	out := []session.PluginRecord{}
	for _, event := range f.agent.Session().Events() {
		if record, ok := session.PluginRecordOf(event); ok && (recordType == "" || record.Type == recordType) {
			out = append(out, record)
		}
	}
	return out
}

// waitRecords is the fixture's `waitRecords`.
func (f *rpbFixture) waitRecords(recordType string, count int) {
	f.t.Helper()
	deadline := stdtime.Now().Add(15 * stdtime.Second)
	for len(f.records(recordType)) < count {
		if stdtime.Now().After(deadline) {
			errorText := "<nil>"
			if e := f.view().Error; e != nil {
				errorText = *e
			}
			f.t.Fatalf("%s: have %d, want %d (reports=%d error=%s)", recordType, len(f.records(recordType)), count, len(f.view().Reports), errorText)
		}
		stdtime.Sleep(time1ms)
	}
	if ok, err := f.sessions.Flush(context.Background(), f.agent.Session()); err != nil || !ok {
		_ = ok // a failing flush listener is part of some cases
	}
	f.settle()
}

func (f *rpbFixture) reports() []IntervalReport { return f.view().Reports }

func (f *rpbFixture) levels() []int {
	out := []int{}
	for _, report := range f.reports() {
		out = append(out, report.Level)
	}
	return out
}

func (f *rpbFixture) appendUser(text string) {
	f.t.Helper()
	if _, err := f.agent.Session().Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *rpbFixture) saveReport(raw map[string]any) {
	f.t.Helper()
	report := mustReport(f.t, raw)
	s := f.agent.Session()
	if err := f.storage().Append(s, RecordReport, func(*TimelineState) (any, error) {
		return ReportRecord{Version: 1, SessionID: string(s.ID()), Report: report}, nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *rpbFixture) whenIdle() {
	f.t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 20*stdtime.Second)
	defer cancel()
	if err := f.agent.WhenIdle(c); err != nil {
		f.t.Fatalf("whenIdle: %v", err)
	}
}

func rpbJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func rpbRanges(report IntervalReport) []TimeRange {
	if report.Ranges == nil {
		return nil
	}
	return *report.Ranges
}

func rpbWork(report IntervalReport) float64 {
	if report.WorkMs == nil {
		return -1
	}
	return *report.WorkMs
}

func rpbHasFailure(f *rpbFixture) bool { return len(f.records(RecordFailure)) > 0 }

// ---- cases ----

func TestReportsWaitsForABackwardWallClockWithoutLosingActivity(t *testing.T) {
	f := rpbRunning(t, nil, nil)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	end := f.reports()[0].End
	calls := len(f.ra.checksOf())
	f.clock.setSystemTime(end - 120000)
	f.advance(60000)
	if len(f.reports()) != 1 || len(f.ra.checksOf()) != calls {
		t.Fatalf("reports=%d checks=%d", len(f.reports()), len(f.ra.checksOf()))
	}
	f.advance(60000)
	if rpbHasFailure(f) {
		t.Fatal("unexpected failure record")
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 2)
	second := f.reports()[1]
	if second.Start != end || second.End != end+60000 {
		t.Fatalf("second = %v..%v, want %v..%v", second.Start, second.End, end, end+60000)
	}
	for _, report := range f.reports() {
		if report.End <= report.Start {
			t.Fatalf("reversed interval %#v", report)
		}
	}
}

func TestReportsCoverCompletedToolWorkWhileAnotherToolIsRunning(t *testing.T) {
	for _, priorWork := range []string{"none", "at the previous boundary", "after the previous boundary"} {
		t.Run(priorWork, func(t *testing.T) {
			adapter := newRpbAdapter()
			f := rpbSetup(t, nil, adapter)
			started, release := newRpbGate(), newRpbGate()
			definition, err := tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
				Name: "slow_read", Description: "Read a delayed fixture", Output: textOutput,
				Execute: func(_ json.RawMessage, exec *tools.ToolExecution) (TextValue, error) {
					started.open()
					select {
					case <-release.ch:
					case <-exec.Signal.Done():
					}
					return TextValue{Content: "Delayed read completed."}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.tools.Register(f.ctx, definition); err != nil {
				t.Fatal(err)
			}
			index := 1
			if priorWork == "none" {
				index = 0
			}
			adapter.set(func(a *rpbAdapter) {
				a.mainActions[index] = func(*llm.GenerateOptions) []rpbCall { return []rpbCall{{"slow_read", "{}"}} }
			})
			offset := 1000.0
			if priorWork == "at the previous boundary" {
				offset = 0
			}
			f.clock.setSystemTime(float64(f.agent.Session().Header().CreatedAt) + offset)
			partial := priorWork == "after the previous boundary"
			cutoff := f.now()
			f.start()
			started.wait(t)
			f.advance(60000)
			if partial {
				f.waitRecords(RecordReport, 1)
				first := f.reports()[0]
				if first.End != cutoff || first.ToolCount != 1 || first.Covered != 1 {
					t.Fatalf("first = %#v (cutoff %v)", first, cutoff)
				}
				context := rpbJSON(adapter.checksOf()[0].Messages)
				if !strings.Contains(context, "Fixture read complete") || strings.Contains(context, "slow_read") {
					t.Fatalf("context = %s", context)
				}
			} else if len(f.reports()) != 0 || len(adapter.checksOf()) != 0 {
				t.Fatalf("reports=%d checks=%d", len(f.reports()), len(adapter.checksOf()))
			}
			f.advance(30000)
			release.open()
			f.readyWait()
			if partial {
				f.advance(30000)
			}
			want := 1
			if partial {
				want = 2
			}
			f.waitRecords(RecordReport, want)
			last := f.reports()[len(f.reports())-1]
			toolCount, covered := 1, 2
			if priorWork == "at the previous boundary" {
				toolCount = 2
			}
			if priorWork == "none" {
				covered = 1
			}
			if last.ToolCount != toolCount || last.Covered != covered {
				t.Fatalf("last = %#v", last)
			}
			checks := adapter.checksOf()
			if !strings.Contains(rpbJSON(checks[len(checks)-1].Messages), "Delayed read completed.") {
				t.Fatal("the completed slow read is missing from the report context")
			}
			if partial && last.Start != cutoff {
				t.Fatalf("last start = %v, want %v", last.Start, cutoff)
			}
		})
	}
}

func TestReportsWaitForTheNextCompleteSnapshotWhenTheSurfaceChanges(t *testing.T) {
	f := rpbRunning(t, nil, nil)
	f.appendUser("Also check the saved results.")
	f.advance(60000)
	if len(f.reports()) != 0 || len(f.ra.checksOf()) != 0 {
		t.Fatalf("reports=%d checks=%d", len(f.reports()), len(f.ra.checksOf()))
	}
}

func TestReportsUseTheLeastIntensiveSupportedAuxiliaryEffort(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.reasoning = &llm.LlmModelReasoningInfo{
		Efforts:       []llm.LlmReasoningEffortInfo{{ID: "brief", Name: "Brief"}, {ID: "maximum", Name: "Maximum"}},
		DefaultEffort: "maximum",
	}
	f := rpbRunning(t, map[string]any{"reportReasoningEffort": "brief", "reportMaxTokens": float64(512)}, adapter)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	mains := adapter.mains()
	if got := mains[len(mains)-1].ReasoningEffort; got != "maximum" {
		t.Fatalf("main effort = %q", got)
	}
	check := adapter.checksOf()[0]
	if check.ReasoningEffort != "brief" || check.MaxTokens == nil || *check.MaxTokens != 512 {
		t.Fatalf("check effort = %q maxTokens = %v", check.ReasoningEffort, check.MaxTokens)
	}
}

func TestReportsRejectAnExplicitUnsupportedReportEffortBeforeRecording(t *testing.T) {
	f := rpbRunning(t, map[string]any{"reportReasoningEffort": "unavailable"}, nil)
	f.advance(60000)
	f.waitRecords(RecordFailure, 1)
	if len(f.ra.checksOf()) != 0 {
		t.Fatalf("checks = %d", len(f.ra.checksOf()))
	}
	if e := f.view().Error; e == nil || !strings.Contains(*e, "unavailable") {
		t.Fatalf("error = %v", e)
	}
	if len(f.records(RecordRequest)) != 0 {
		t.Fatal("a request was recorded")
	}
	if f.agent.Status() != coreagent.StatusRunning {
		t.Fatalf("status = %v", f.agent.Status())
	}
}

func TestReportsReportOneToolCallAndLeaveTheMainTaskRunning(t *testing.T) {
	f := rpbRunning(t, nil, nil)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	first := f.reports()[0]
	if !reflect.DeepEqual(first.Summary, rpbSummary) || first.ToolCount != 1 {
		t.Fatalf("report = %#v", first)
	}
	checks := f.ra.checksOf()
	if len(checks) != 1 || f.agent.Status() != coreagent.StatusRunning {
		t.Fatalf("checks=%d status=%v", len(checks), f.agent.Status())
	}
	request := f.records(RecordRequest)
	if len(request) != 1 {
		t.Fatalf("request records = %d", len(request))
	}
	var recorded struct {
		ContextSeq   int `json:"contextSeq"`
		PrefixLength int `json:"prefixLength"`
		Request      struct {
			Purpose  string            `json:"purpose"`
			Messages []json.RawMessage `json:"messages"`
		} `json:"request"`
	}
	if _, err := zParse(requestRecordSchema, request[0].Data); err != nil {
		t.Fatalf("request record: %v", err)
	}
	if err := json.Unmarshal([]byte(rpbData(t, request[0].Data)), &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.PrefixLength <= 0 || recorded.Request.Purpose != ReportPurpose {
		t.Fatalf("recorded = %+v", recorded)
	}
	s := f.agent.Session()
	header := s.Header()
	replay, err := session.NewSession(s.ID(), s.SnapshotEvents(0, session.SessionLogOffset(recorded.ContextSeq+1)), &header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	derived, err := replay.DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	rebuilt := []any{}
	for _, message := range derived[:recorded.PrefixLength] {
		rebuilt = append(rebuilt, json.RawMessage(rpbJSON(message)))
	}
	for _, message := range recorded.Request.Messages {
		rebuilt = append(rebuilt, message)
	}
	if got, want := rpbJSON(rebuilt), rpbJSON(checks[0].Messages); got != want {
		t.Fatalf("replayed request differs:\n%s\n%s", got, want)
	}
}

func TestReportsKeepToolResultsAsContextWithoutOfferingTheMainTools(t *testing.T) {
	f := rpbRunning(t, nil, nil)
	mains := f.ra.mains()
	main := mains[len(mains)-1]
	original := rpbJSON([]any{main.Messages, main.Tools, main.System})
	if !slices.ContainsFunc(main.Tools, func(tool llm.ToolSchema) bool { return tool.Name == "echo" }) {
		t.Fatal("the main request does not offer echo")
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	request := f.ra.checksOf()[0]
	if !strings.Contains(rpbJSON(request.Messages), "Fixture read complete") || request.Tools != nil {
		t.Fatalf("report request tools = %v", request.Tools)
	}
	mains = f.ra.mains()
	main = mains[len(mains)-1]
	if rpbJSON([]any{main.Messages, main.Tools, main.System}) != original {
		t.Fatal("the main request changed")
	}
	if f.agent.Status() != coreagent.StatusRunning {
		t.Fatalf("status = %v", f.agent.Status())
	}
}

func TestReportsBoundResponseContentWithoutChargingFramingForTinyDeltas(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.tinyDeltas = true
	f := rpbRunning(t, map[string]any{"maxResponseBytes": float64(len(adapter.answer) + 128)}, adapter)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	if !reflect.DeepEqual(f.reports()[0].Summary, rpbSummary) {
		t.Fatalf("summary = %#v (error %v)", f.reports()[0].Summary, f.view().Error)
	}
}

func TestReportsHardCodeNoActivityWithoutCallingTheModel(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.calls = 0
	f := rpbRunning(t, map[string]any{"language": "en"}, adapter)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	first := f.reports()[0]
	if first.Source != "no-activity" || first.ToolCount != 0 || !reflect.DeepEqual(first.Summary.Progress, []string{"No activity."}) {
		t.Fatalf("first = %#v", first)
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 2)
	if len(f.reports()) != 2 || len(adapter.checksOf()) != 0 {
		t.Fatalf("reports=%d checks=%d", len(f.reports()), len(adapter.checksOf()))
	}
}

func TestReportsRollCompletedChildrenUpForAQuietHierarchy(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.calls = 0
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2), float64(2)}}, adapter)
	for _, count := range []int{1, 3, 4, 7} {
		f.advance(60000)
		f.waitRecords(RecordReport, count)
	}
	if got := f.levels(); !slices.Equal(got, []int{0, 0, 1, 0, 0, 1, 2}) {
		t.Fatalf("levels = %v", got)
	}
	if last := f.reports()[6]; len(last.Children) != 2 {
		t.Fatalf("children = %v", last.Children)
	}
	if len(adapter.checksOf()) != 0 {
		t.Fatalf("checks = %d", len(adapter.checksOf()))
	}
}

func TestReportsUseTheEditablePromptForBaseReportsAndRollups(t *testing.T) {
	f := rpbRunning(t, map[string]any{"summaryPrompt": "Custom short report instructions.", "rollupFactors": []any{float64(2)}}, nil)
	for _, count := range []int{1, 3} {
		f.advance(60000)
		f.waitRecords(RecordReport, count)
	}
	checks := f.ra.checksOf()
	if len(checks) != 2 {
		t.Fatalf("checks = %d", len(checks))
	}
	for _, check := range checks {
		if !strings.Contains(rpbJSON(check.Messages), "Custom short report instructions.") {
			t.Fatal("a report request lacks the editable prompt")
		}
	}
	if got := f.levels(); !slices.Equal(got, []int{0, 0, 1}) {
		t.Fatalf("levels = %v", got)
	}
}

func TestReportsUseTheCurrentPluginLanguageForBothLevels(t *testing.T) {
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2)}, "levelPrompts": []any{"", "Combine the child results."}}, nil)
	mains := f.ra.mains()
	original := rpbJSON(mains[len(mains)-1].Messages)
	delSetVolatile(t, f.storage().config.input.Language, "zh-CN")
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	base := f.ra.checksOf()[0]
	if !strings.Contains(rpbJSON(base.Messages), "Fix session recovery.") {
		t.Fatal("the base report lacks the conversation")
	}
	if !strings.Contains(rpbJSON(base.Messages[len(base.Messages)-1]), "All titles, descriptions, user-facing texts must be written in 简体中文.") {
		t.Fatalf("question = %s", rpbJSON(base.Messages[len(base.Messages)-1]))
	}
	if rpbJSON(base.Messages[:len(base.Messages)-1]) != original {
		t.Fatal("the captured prefix changed")
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 3)
	if got := f.reports()[1].Summary.Progress; !slices.Equal(got, []string{"无活动。"}) {
		t.Fatalf("no-activity text = %v", got)
	}
	checks := f.ra.checksOf()
	rollup := checks[len(checks)-1]
	if rollup.System == nil || !strings.Contains(*rollup.System, "written in 简体中文.") {
		t.Fatalf("rollup system = %v", rollup.System)
	}
	if len(rollup.Messages) != 1 {
		t.Fatalf("rollup messages = %d", len(rollup.Messages))
	}
	text := rpbJSON(rollup.Messages)
	if !strings.Contains(text, "Combine the child results.") || strings.Contains(text, "Fix session recovery.") ||
		!strings.Contains(rollup.Messages[0].Content[0].Text, `"start"`) {
		t.Fatalf("rollup = %s", text)
	}
	mains = f.ra.mains()
	if rpbJSON(mains[len(mains)-1].Messages) != original {
		t.Fatal("the working agent's request changed")
	}
	registry, _ := cordis.Get(f.ctx, coreagent.Key)
	if got := len(registry.List()); got != 1 {
		t.Fatalf("agents = %d", got)
	}
}

func TestReportsSummarizeMixedChildrenAfterASurfaceEventInvalidatesTheSnapshot(t *testing.T) {
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2)}, "levelPrompts": []any{"", "Condense child reports."}}, nil)
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	f.appendUser("Continue the review.")
	f.advance(60000)
	f.waitRecords(RecordReport, 3)
	if rpbHasFailure(f) {
		t.Fatalf("failure: %v", f.view().Error)
	}
	got := []string{}
	for _, report := range f.reports() {
		got = append(got, fmt.Sprintf("%d:%s", report.Level, report.Source))
	}
	if !slices.Equal(got, []string{"0:model", "0:no-activity", "1:model"}) {
		t.Fatalf("reports = %v", got)
	}
	checks := f.ra.checksOf()
	rollup := checks[len(checks)-1]
	text := rpbJSON(rollup.Messages)
	if len(rollup.Messages) != 1 || !strings.Contains(text, "Condense child reports.") || strings.Contains(text, "Fix session recovery.") {
		t.Fatalf("rollup = %s", text)
	}
	if children := f.reports()[2].Children; len(children) != 2 {
		t.Fatalf("children = %v", children)
	}
}

func TestReportsKeepLiveSettingsAndApplyCadenceAndPromptChanges(t *testing.T) {
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2)}}, nil)
	input := f.storage().config.input
	delSetVolatile(t, input.IntervalMs, float64(120000))
	delSetVolatile(t, input.SummaryPrompt, "New concise prompt.")
	delSetVolatile(t, input.LevelPrompts, []any{"", "New rollup instructions."})
	f.advance(119999)
	if len(f.reports()) != 0 {
		t.Fatalf("early reports = %d", len(f.reports()))
	}
	f.advance(1)
	f.waitRecords(RecordReport, 1)
	if !strings.Contains(rpbJSON(f.ra.checksOf()[0].Messages), "New concise prompt.") {
		t.Fatal("the new prompt was not used")
	}
	f.advance(119999)
	if len(f.reports()) != 1 {
		t.Fatalf("reports = %d", len(f.reports()))
	}
	f.advance(1)
	f.waitRecords(RecordReport, 3)
	work := []float64{}
	for _, report := range f.reports() {
		if report.Level == 0 {
			work = append(work, rpbWork(report))
		}
		if report.Policy != "[120000,2]" {
			t.Fatalf("policy = %q", report.Policy)
		}
	}
	if !slices.Equal(work, []float64{120000, 120000}) {
		t.Fatalf("base work = %v", work)
	}
	checks := f.ra.checksOf()
	if !strings.Contains(rpbJSON(checks[len(checks)-1].Messages), "New rollup instructions.") {
		t.Fatal("the new rollup prompt was not used")
	}
	if got := rpbWork(f.reports()[2]); got != 240000 {
		t.Fatalf("rollup work = %v", got)
	}
}

func TestReportsRetryAMalformedResponseWithoutConsumingTheWatermark(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.answer = "not JSON"
	f := rpbRunning(t, nil, adapter)
	f.advance(60000)
	f.waitRecords(RecordFailure, 1)
	if len(f.reports()) != 0 || len(adapter.checksOf()) != 2 {
		t.Fatalf("reports=%d checks=%d", len(f.reports()), len(adapter.checksOf()))
	}
	adapter.set(func(a *rpbAdapter) { a.answer = stringify(rpbSummary) })
	f.advance(60000)
	f.waitRecords(RecordReport, 1)
	first := f.reports()[0]
	if first.ToolCount != 1 || rpbWork(first) != 120000 || len(adapter.checksOf()) != 3 {
		t.Fatalf("first = %#v checks = %d", first, len(adapter.checksOf()))
	}
}

func TestReportsWaitForAnAdmittedModelRouteBeforeRollingUpSavedModelReports(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.calls = 0
	f := rpbSetup(t, map[string]any{"rollupFactors": []any{float64(2)}}, adapter)
	end := f.now() + 1
	f.saveReport(map[string]any{
		"id": "saved-model", "level": float64(0), "start": end - 60000, "end": end, "policy": "[60000,2]",
		"children": []any{}, "source": "model", "toolCount": float64(1), "covered": float64(0), "contextSeq": float64(0),
		"summary": rpbSummaryValue(),
	})
	f.advance(60001)
	admitted, release := newRpbGate(), newRpbGate()
	off, err := coreagent.OnWaterfallWithOptions(f.agent.Ctx(), coreagent.EventRequest, cordis.EventOptions{Prepend: true},
		func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
			admitted.open()
			<-release.ch
			return next()
		})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		release.open()
		off.Dispose()
	}()
	f.start()
	admitted.wait(t)
	f.waitRecords(RecordReport, 2)
	if got := f.levels(); !slices.Equal(got, []int{0, 0}) || len(adapter.checksOf()) != 0 {
		t.Fatalf("levels = %v checks = %d", got, len(adapter.checksOf()))
	}
	release.open()
	f.waitRecords(RecordReport, 3)
	last := f.reports()[2]
	if last.Level != 1 || len(last.Children) != 2 || last.Children[0] != "saved-model" || len(adapter.checksOf()) != 1 {
		t.Fatalf("rollup = %#v checks = %d", last, len(adapter.checksOf()))
	}
}

func rpbSummaryValue() map[string]any {
	return map[string]any{
		"progress":      []any{rpbSummary.Progress[0], rpbSummary.Progress[1]},
		"uncertainties": []any{}, "userActions": []any{},
	}
}

func TestReportsRollUpSavedReportsLackingGenerationAndActivityTimes(t *testing.T) {
	adapter := newRpbAdapter()
	f := rpbSetup(t, map[string]any{"rollupFactors": []any{float64(2)}}, adapter)
	end := f.now() + 60000
	save := func(id string, level int, start, end float64, children []any) {
		f.saveReport(map[string]any{
			"id": id, "level": float64(level), "start": start, "end": end, "policy": "[60000,2]", "children": children,
			"source": "no-activity", "toolCount": float64(0), "covered": float64(0), "contextSeq": float64(0),
			"summary": rpbSummaryValue(),
		})
	}
	save("old-base", 0, end-120000, end-60000, []any{})
	save("old-rollup", 1, end-120000, end-60000, []any{"old-base"})
	save("new-base", 0, end-60000, end, []any{})
	// The turn-start check first acknowledges the saved reports with a durable
	// flush. In DSH that flush is real I/O, so the fixture model's instant tool
	// steps land before the draft is read; hold the flush until the main task
	// is ready to make that ordering deterministic here.
	adapter.mu.Lock()
	ready := adapter.ready
	adapter.mu.Unlock()
	if _, err := session.OnFlush(f.ctx, func(context.Context, *session.Session) error {
		select {
		case <-ready.ch:
		case <-stdtime.After(10 * stdtime.Second):
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.advance(120000)
	f.start()
	f.readyWait()
	f.waitRecords(RecordReport, 5)
	last := f.reports()[len(f.reports())-1]
	if last.Level != 1 || rpbWork(last) != 60000 || len(last.Children) != 2 || last.Children[0] != "new-base" {
		t.Fatalf("rollup = %#v", last)
	}
	if ranges := rpbRanges(last); ranges == nil || len(ranges) != 0 {
		t.Fatalf("ranges = %v", last.Ranges)
	}
	if got := len(adapter.checksOf()); got != 2 {
		t.Fatalf("checks = %d", got)
	}
}

func TestReportsCommitABufferedReportOnceWhenAReportFlushFails(t *testing.T) {
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2)}}, nil)
	var failed sync.Once
	if _, err := session.OnFlush(f.ctx, func(_ context.Context, s *session.Session) error {
		if s != f.agent.Session() || len(f.reports()) != 1 {
			return nil
		}
		var err error
		failed.Do(func() { err = errors.New("Temporary report flush failure") })
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.advance(60000)
	f.waitRecords(RecordFailure, 1)
	first := f.reports()[0]
	f.advance(60000)
	f.waitRecords(RecordReport, 3)
	bases := []IntervalReport{}
	for _, report := range f.reports() {
		if report.Level == 0 {
			bases = append(bases, report)
		}
	}
	if len(bases) != 2 || bases[1].Start != first.End || bases[1].ToolCount != 0 || rpbWork(bases[1]) != 60000 {
		t.Fatalf("bases = %#v", bases)
	}
	if got := rpbWork(f.reports()[len(f.reports())-1]); got != 120000 {
		t.Fatalf("rollup work = %v", got)
	}
	if got := len(f.ra.checksOf()); got != 2 {
		t.Fatalf("checks = %d", got)
	}
}

func TestReportsCountMainWorkDuringAnAuxiliaryQueryTowardTheNextReport(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.checkRelease = newRpbGate()
	f := rpbRunning(t, nil, adapter)
	f.advance(60000)
	adapter.checkStarted.wait(t)
	f.advance(30000)
	adapter.checkRelease.open()
	f.waitRecords(RecordReport, 1)
	f.advance(60000)
	f.waitRecords(RecordReport, 2)
	reports := f.reports()
	if got := []float64{rpbWork(reports[0]), rpbWork(reports[1])}; !slices.Equal(got, []float64{60000, 90000}) {
		t.Fatalf("work = %v", got)
	}
	if reports[0].CreatedAt == nil || *reports[0].CreatedAt != reports[0].End+30000 {
		t.Fatalf("createdAt = %v end = %v", reports[0].CreatedAt, reports[0].End)
	}
}

func TestReportsAbortAndDrainASummaryWhenThePluginUnloads(t *testing.T) {
	adapter := newRpbAdapter()
	adapter.checkRelease = newRpbGate()
	f := rpbRunning(t, nil, adapter)
	f.advance(60000)
	adapter.checkStarted.wait(t)
	adapter.mu.Lock()
	active := adapter.active
	adapter.mu.Unlock()
	if active != 1 {
		t.Fatalf("active = %d", active)
	}
	delDisposePlugin(f.timelineFixture)
	adapter.mu.Lock()
	active = adapter.active
	adapter.mu.Unlock()
	if active != 0 {
		t.Fatalf("active after unload = %d", active)
	}
	f.advance(600000)
	if got := len(adapter.checksOf()); got != 1 {
		t.Fatalf("checks = %d", got)
	}
}

func TestReportsCatchUpDueLevelsAfterIdleWithoutCountingIdleTime(t *testing.T) {
	for _, hours := range []float64{1, 4} {
		t.Run(fmt.Sprintf("%vh", hours), func(t *testing.T) {
			f := rpbRunning(t, map[string]any{"intervalMs": float64(900000), "rollupFactors": []any{float64(4), float64(4)}}, nil)
			start := f.now()
			f.advance(24000)
			f.releaseMain()
			f.whenIdle()
			f.advance(hours * 3600000)
			if len(f.reports()) != 0 || len(f.ra.checksOf()) != 0 {
				t.Fatalf("reports=%d checks=%d while idle", len(f.reports()), len(f.ra.checksOf()))
			}
			f.ra.rearm()
			f.start()
			f.readyWait()
			levels := []int{0, 1}
			if hours == 4 {
				levels = []int{0, 1, 2}
			}
			f.waitRecords(RecordReport, len(levels))
			if got := f.levels(); !slices.Equal(got, levels) {
				t.Fatalf("levels = %v", got)
			}
			if f.reports()[0].ToolCount != 1 {
				t.Fatalf("toolCount = %d", f.reports()[0].ToolCount)
			}
			for _, report := range f.reports() {
				if rpbWork(report) != 24000 || !reflect.DeepEqual(rpbRanges(report), []TimeRange{{start, start + 24000}}) ||
					report.CreatedAt == nil || *report.CreatedAt != start+24000+hours*3600000 {
					t.Fatalf("report = %#v (start %v)", report, start)
				}
			}
			if f.agent.Status() != coreagent.StatusRunning {
				t.Fatalf("status = %v", f.agent.Status())
			}
			f.settle()
			if len(f.reports()) != len(levels) {
				t.Fatalf("reports = %d", len(f.reports()))
			}
		})
	}
}

var rpbReportID = regexp.MustCompile(`^report-[0-9a-f]{16}$`)

func TestReportsReconcileUncoveredWorkAcrossAPluginReload(t *testing.T) {
	f := rpbRunning(t, map[string]any{"rollupFactors": []any{float64(2)}}, nil)
	start := f.now()
	f.advance(24000)
	f.releaseMain()
	f.whenIdle()
	delDisposePlugin(f.timelineFixture)
	f.advance(3600000)
	if _, err := f.ctx.Plugin(&Plugin{}, map[string]any{"intervalMs": float64(60000), "rollupFactors": []any{float64(2)}}); err != nil {
		t.Fatal(err)
	}
	f.ra.rearm()
	f.start()
	f.readyWait()
	f.waitRecords(RecordReport, 2)
	first := f.reports()[0]
	if first.ToolCount != 1 || rpbWork(first) != 24000 || !reflect.DeepEqual(rpbRanges(first), []TimeRange{{start, start + 24000}}) ||
		!rpbReportID.MatchString(first.ID) {
		t.Fatalf("first = %#v (start %v)", first, start)
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 3)
	if !reflect.DeepEqual(f.reports()[0], first) {
		t.Fatalf("the first report changed: %#v", f.reports()[0])
	}
	f.advance(60000)
	f.waitRecords(RecordReport, 5)
	last := f.reports()[len(f.reports())-1]
	if last.Level != 1 || rpbWork(last) != 120000 ||
		!reflect.DeepEqual(rpbRanges(last), []TimeRange{{start + 3624000, start + 3744000}}) {
		t.Fatalf("rollup = %#v (start %v)", last, start)
	}
}

func TestReportsRetryAFailedRollupBeforeAnotherBaseReportIsDue(t *testing.T) {
	f := rpbRunning(t, map[string]any{"intervalMs": float64(600000), "rollupFactors": []any{2.5}}, nil)
	for _, count := range []int{1, 2} {
		f.advance(600000)
		f.waitRecords(RecordReport, count)
	}
	f.ra.set(func(a *rpbAdapter) { a.fail = true })
	f.advance(300000)
	f.waitRecords(RecordFailure, 1)
	if got := f.levels(); !slices.Equal(got, []int{0, 0}) {
		t.Fatalf("levels = %v", got)
	}
	f.ra.set(func(a *rpbAdapter) { a.fail = false })
	f.advance(59999)
	if len(f.reports()) != 2 {
		t.Fatalf("reports = %d", len(f.reports()))
	}
	f.advance(1)
	f.waitRecords(RecordReport, 3)
	reports := f.reports()
	if got := f.levels(); !slices.Equal(got, []int{0, 0, 1}) {
		t.Fatalf("levels = %v", got)
	}
	if !slices.Equal(reports[2].Children, []string{reports[0].ID, reports[1].ID}) {
		t.Fatalf("children = %v", reports[2].Children)
	}
	if got := len(f.ra.checksOf()); got != 3 {
		t.Fatalf("checks = %d", got)
	}
	if e := f.view().Error; e != nil {
		t.Fatalf("error = %q", *e)
	}
}

func rpbData(t *testing.T, value sf.Value) string {
	t.Helper()
	encoded, err := sf.MarshalJS(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
