// Test composition (Go-only glue): a real host for Timeline — the real
// session store, JSONL persistence, session projections, system prompt, tool
// runtime, agent registry, the production AgentLoop, and a scripted model
// adapter. Mirrors DSH packages/experimental/timeline/tests/fixture.ts.

package timeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// timelineAdapter scripts main-turn and auxiliary model calls: main turns
// answer with one tool call per recorded action, auxiliary report calls answer
// with the queued summary JSON.
type timelineAdapter struct {
	mu       sync.Mutex
	main     []*llm.GenerateOptions
	checks   []*llm.GenerateOptions
	answers  []string
	steps    int
	calls    int
	fail     bool
	mainStep func(options *llm.GenerateOptions) []llm.StreamChunk
	// mainStarted, when non-nil, closes after the first main request arrives.
	mainStarted chan struct{}
	startOnce   sync.Once
	// mainRelease, when non-nil, holds every main request until it is closed
	// or the request signal ends (the "turn still running" fixture).
	mainRelease chan struct{}
	// secondStarted closes when the second main request arrives.
	secondStarted chan struct{}
	// mainCalls counts main requests for mainStep.
	mainCalls int
}

func (a *timelineAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	isMain := options.Purpose == ""
	if isMain {
		a.main = append(a.main, options)
		step := a.mainStep
		started, release, second := a.mainStarted, a.mainRelease, a.secondStarted
		secondCall := len(a.main) == 2
		a.mu.Unlock()
		if started != nil {
			a.startOnce.Do(func() { close(started) })
		}
		if secondCall && second != nil {
			select {
			case <-second:
			default:
				close(second)
			}
		}
		if release != nil && len(a.main) > 1 {
			if options.Signal != nil {
				select {
				case <-release:
				case <-options.Signal.Done():
					return llm.FailedStream(options.Signal.Err())
				}
			} else {
				<-release
			}
		}
		if step != nil {
			return llm.ChunksOf(step(options)...)
		}
		return llm.ChunksOf(textChunksOf("Main task finished.")...)
	}
	a.checks = append(a.checks, options)
	fail := a.fail
	answer := `{"progress":["The session recovery fix is in place."],"uncertainties":[],"userActions":[]}`
	if len(a.answers) > 0 {
		answer, a.answers = a.answers[0], a.answers[1:]
	}
	a.mu.Unlock()
	if fail {
		return llm.FailedStream(errors.New("Fixture summary failure"))
	}
	return llm.ChunksOf(textChunksOf(answer)...)
}

func textChunksOf(text string) []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
}

// timelineFixture is one composed Timeline host.
type timelineFixture struct {
	t        *testing.T
	ctx      cordis.Context
	root     string
	agent    coreagent.Agent
	adapter  *timelineAdapter
	sessions *session.SessionStore
	llm      *llm.LlmRuntime
	tools    *tools.ToolsService
	sequence atomic.Int64
}

// fixtureConfig is the plugin configuration the fixture activates.
func fixtureConfig(overrides map[string]any) map[string]any {
	config := map[string]any{"intervalMs": float64(86400000), "rollupFactors": []any{}}
	for key, value := range overrides {
		config[key] = value
	}
	return config
}

// setupTimeline composes the host and one caller Agent.
func setupTimeline(t *testing.T, overrides map[string]any) *timelineFixture {
	t.Helper()
	return setupTimelineHost(t, overrides, false)
}

// setupTimelineHost composes the host; withConnection also mounts the web
// server and the client-connection service, which the owner RPC channel needs.
func setupTimelineHost(t *testing.T, overrides map[string]any, withConnection bool) *timelineFixture {
	t.Helper()
	f := &timelineFixture{t: t, root: t.TempDir(), adapter: &timelineAdapter{}}
	f.ctx = cordis.Root()
	t.Cleanup(func() { _ = f.ctx.DisposeAll() })
	// The minimum interval keeps scheduler tests explicit; production defaults
	// are covered by the configuration suite.
	if _, ok := overrides["rollupFactors"]; !ok {
		overrides = cloneMap(overrides)
	}
	if overrides == nil {
		overrides = map[string]any{}
	}
	if _, ok := overrides["intervalMs"]; !ok {
		overrides["intervalMs"] = float64(86400000)
	}
	if _, ok := overrides["rollupFactors"]; !ok {
		overrides["rollupFactors"] = []any{}
	}
	if err := agentlooptestkit.MountDependencies(f.ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := f.ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": f.root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatalf("persistence: %v", err)
	}
	if withConnection {
		for _, entry := range []struct {
			plugin cordis.Plugin
			config cordis.Value
		}{
			{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
			{connection.Plugin{}, nil},
		} {
			if _, err := f.ctx.Plugin(entry.plugin, entry.config); err != nil {
				t.Fatalf("%s: %v", entry.plugin.Name(), err)
			}
		}
	}
	f.llm, _ = cordis.Get(f.ctx, llm.Key)
	f.tools, _ = cordis.Get(f.ctx, tools.Key)
	f.sessions, _ = cordis.Get(f.ctx, session.Key)
	if _, err := f.llm.RegisterAdapter(f.ctx, []string{"fixture"}, f.adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	echo, err := tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name: "echo", Description: "Read a fixture",
		Execute: func(json.RawMessage, *tools.ToolExecution) (TextValue, error) {
			return TextValue{Content: "Fixture read complete"}, nil
		},
		Output: textOutput,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.Register(f.ctx, echo); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ctx.Plugin(&Plugin{}, overrides); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	harness, err := agentlooptestkit.MountHarness(f.ctx)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	agent, err := harness.Create(session.SessionID("timeline-fixture"), &coreagent.AgentOptions{
		Provider: "fixture", Model: "timeline",
	}, &session.SessionHeaderMeta{Cwd: f.root})
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	f.agent = agent
	return f
}

// storage reads the Timeline service.
func (f *timelineFixture) storage() *TimelineStorage {
	t := f.t
	t.Helper()
	service, ok := cordis.Get(f.ctx, Key)
	if !ok || service == nil {
		t.Fatal("the timeline service is missing")
	}
	return service
}

// state is the current recovery state of the caller Session.
func (f *timelineFixture) state() *TimelineState { return f.storage().StateOf(f.agent.Session()) }

// view is the current user view.
func (f *timelineFixture) view() *TimelineView { return f.state().View }

// tool executes one registered tool as the caller Agent.
func (f *timelineFixture) tool(name string, args any) (any, error) {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	definition, err := f.tools.Get(name, nil)
	if err != nil || definition == nil {
		f.t.Fatalf("tool %s: %v", name, err)
	}
	sequence := f.sequence.Add(1)
	return definition.Execute(raw, &tools.ToolExecution{
		CallID: llm.ToolCallID("fixture-" + itoa(int(sequence))), Agent: f.agent, Signal: context.Background(),
	})
}

// mustTool executes one tool and fails the test on an error.
func (f *timelineFixture) mustTool(name string, args any) any {
	f.t.Helper()
	value, err := f.tool(name, args)
	if err != nil {
		f.t.Fatalf("%s(%v): %v", name, args, err)
	}
	return value
}

// text is the rendered content of a TextValue result.
func (f *timelineFixture) text(name string, args any) string {
	f.t.Helper()
	value := f.mustTool(name, args)
	switch typed := value.(type) {
	case TextValue:
		return typed.Content
	case TaskValue:
		return typed.Content
	}
	f.t.Fatalf("%s returned %T", name, value)
	return ""
}

// startTree starts one tree and returns its id.
func (f *timelineFixture) startTree(title string) string {
	f.t.Helper()
	f.text(ToolTree, map[string]any{"action": "start", "title": title})
	return string(f.view().ActiveTreeID)
}

// edit applies one owner edit through the live storage.
func (f *timelineFixture) edit(edit UserEdit) (any, error) {
	return f.storage().Edit(edit)
}

// flush flushes the caller Session through its persistence listener.
func (f *timelineFixture) flush() {
	f.t.Helper()
	ok, err := f.sessions.Flush(context.Background(), f.agent.Session())
	if err != nil || !ok {
		f.t.Fatalf("flush = %v, %v", ok, err)
	}
}

// manualClock is the real wall clock plus a settable offset with hand-fired
// timers. Session events keep real timestamps, so tests anchor the schedule to
// the recorded turn start instead of freezing the clock.
type manualClock struct {
	mu     sync.Mutex
	offset float64
	nextID int
	timers []*manualTimer
}

// manualTimer is one pending timer.
type manualTimer struct {
	clock   *manualClock
	due     float64
	seq     int
	fire    func()
	stopped bool
}

// Now implements Clock.
func (c *manualClock) Now() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base() + c.offset
}

// base is the real wall clock this manual clock offsets.
func (c *manualClock) base() float64 { return float64(stdtime.Now().UnixMilli()) }

// AfterFunc implements Clock.
func (c *manualClock) AfterFunc(d stdtime.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	timer := &manualTimer{
		clock: c, due: c.base() + c.offset + float64(d/stdtime.Millisecond), seq: c.nextID, fire: f,
	}
	c.timers = append(c.timers, timer)
	return timer
}

// AdvanceTo moves the clock to at least the deadline and fires due timers.
func (c *manualClock) AdvanceTo(deadline float64) {
	c.mu.Lock()
	now := c.base() + c.offset
	if now < deadline {
		c.offset += deadline - now
	}
	due := []*manualTimer{}
	remaining := []*manualTimer{}
	for _, timer := range c.timers {
		if timer.stopped {
			continue
		}
		if timer.due <= c.base()+c.offset {
			due = append(due, timer)
		} else {
			remaining = append(remaining, timer)
		}
	}
	c.timers = remaining
	c.mu.Unlock()
	for _, timer := range due {
		timer.stopped = true
		timer.fire()
	}
}

// Stop implements Timer.
func (t *manualTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped {
		return false
	}
	t.stopped = true
	for index, timer := range t.clock.timers {
		if timer == t {
			t.clock.timers = append(t.clock.timers[:index], t.clock.timers[index+1:]...)
			break
		}
	}
	return true
}

// waitFor polls until the predicate holds within a real-time budget.
func waitFor(t *testing.T, budget stdtime.Duration, predicate func() bool) {
	t.Helper()
	deadline := stdtime.Now().Add(budget)
	for stdtime.Now().Before(deadline) {
		if predicate() {
			return
		}
		stdtime.Sleep(2 * stdtime.Millisecond)
	}
	t.Fatal("condition did not hold in time")
}

// cloneMap copies a configuration map.
func cloneMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	out := map[string]any{}
	for key, value := range source {
		out[key] = value
	}
	return out
}

// containsAll reports whether every substring occurs.
func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
