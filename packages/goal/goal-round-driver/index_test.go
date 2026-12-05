// Port of DSH packages/goal/goal-round-driver/tests/goal-round-driver.spec.ts
// (the Go forms): automatic rounds, the round limit, host pause, max-tokens
// disarm, unload disarm, and the rendered prompt.

package goalrounddriver_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/goal/goal-round-driver"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// scriptEntry is one scripted model call: a text answer, a max-tokens answer,
// or a hang until cancellation.
type scriptEntry struct {
	text      string
	maxTokens bool
	hang      bool
}

// scriptedAdapter records requests and answers from a script.
type scriptedAdapter struct {
	mu       sync.Mutex
	script   []scriptEntry
	requests []*llm.GenerateOptions
}

// Stream implements llm.LlmAdapter.
func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	var entry scriptEntry
	if len(a.script) > 0 {
		entry, a.script = a.script[0], a.script[1:]
	}
	a.mu.Unlock()
	if entry.hang {
		return func(yield func(llm.StreamChunk, error) bool) {
			if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
				return
			}
			if !yield(llm.TextDeltaChunk(0, "partial"), nil) {
				return
			}
			<-options.Signal.Done()
			yield(llm.StreamChunk{}, options.Signal.Err())
		}
	}
	text := entry.text
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	chunks = append(chunks, llm.BlockEndChunk(0, llm.TextBlock(text)))
	if entry.maxTokens {
		chunks = append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil))
	} else {
		chunks = append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil))
	}
	return llm.ChunksOf(chunks...)
}

// calls reports how many model calls were made.
func (a *scriptedAdapter) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// requestText joins one request's user-visible text.
func requestText(options *llm.GenerateOptions) string {
	var builder strings.Builder
	for _, message := range options.Messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				builder.WriteString(block.Text)
				builder.WriteString("\n")
			}
		}
	}
	return builder.String()
}

// harness is one mounted driver composition.
type harness struct {
	ctx     cordis.Context
	agents  *agent.AgentRegistry
	goals   *goal.GoalService
	adapter *scriptedAdapter
	agent   agent.Agent
	driver  *cordis.Fiber
}

// newHarness mounts the dependency stack, the goal service, the driver, and a
// production AgentLoop with a scripted adapter.
func newHarness(t *testing.T, script ...scriptEntry) *harness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	if _, err := ctx.Plugin(&goal.Plugin{}, nil); err != nil {
		t.Fatalf("goals: %v", err)
	}
	driverFiber, err := ctx.Plugin(&goalrounddriver.Plugin{}, nil)
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	harnessDriver, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatalf("agent loop: %v", err)
	}
	adapter := &scriptedAdapter{script: script}
	llmService, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatalf("adapter: %v", err)
	}
	created, err := harnessDriver.Create(session.SessionID("goal-round-driver-test"),
		&agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	goals, _ := cordis.Get(ctx, goal.Key)
	return &harness{ctx: ctx, agents: agents, goals: goals, adapter: adapter, agent: created, driver: driverFiber}
}

// waitFor polls until the predicate holds.
func waitFor(t *testing.T, budget time.Duration, predicate func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		if predicate() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return predicate()
}

// turnEndKinds lists one session's turn/end reason kinds.
func turnEndKinds(s *session.Session) []string {
	kinds := []string{}
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type != session.EventTurnEnd {
			continue
		}
		if data, err := session.DecodeData[session.TurnEndData](event); err == nil {
			kinds = append(kinds, data.Reason.Kind)
		}
	}
	return kinds
}

// current reads the current goal view.
func (h *harness) current(t *testing.T) *goal.GoalView {
	t.Helper()
	view, err := h.goals.Get(h.agent)
	if err != nil {
		t.Fatalf("get goal: %v", err)
	}
	return view
}

func TestRendersTheGoalRoundPrompt(t *testing.T) {
	view := goal.GoalView{GoalSnapshot: goal.GoalSnapshot{ID: "goal-1", Revision: 1, Objective: "ship the port",
		Phase: goal.PhaseActive, MaxGoalRounds: 3}}
	content := goalrounddriver.RenderGoalRoundPrompt(view, 2)
	if len(content) != 1 || content[0].Type != llm.BlockText {
		t.Fatalf("content = %+v", content)
	}
	expected := "<goal_round>\nObjective: \"ship the port\"\nRound: 2/3\n\nContinue working toward the objective in this same session."
	if !strings.HasPrefix(content[0].Text, expected) {
		t.Fatalf("prompt = %q", content[0].Text)
	}
	if !strings.HasSuffix(content[0].Text, "</goal_round>") {
		t.Fatalf("prompt suffix = %q", content[0].Text)
	}
}

func TestDrivesRoundsUntilTheLimit(t *testing.T) {
	h := newHarness(t, scriptEntry{text: "round one"}, scriptEntry{text: "round two"})
	if _, err := h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "continue", MaxGoalRounds: int64Ptr(2)}); err != nil {
		t.Fatalf("create goal: %v", err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		view := h.current(t)
		return view != nil && view.Phase == goal.PhaseBlocked
	}) {
		t.Fatalf("goal never blocked: %+v", h.current(t))
	}
	view := h.current(t)
	if view.RoundsStarted != 2 || view.BlockedReason == nil || view.BlockedReason.Code != "round-limit" {
		t.Fatalf("goal = %+v", view)
	}
	if h.adapter.calls() != 2 {
		t.Fatalf("model calls = %d", h.adapter.calls())
	}
	if text := requestText(h.adapter.requests[0]); !strings.Contains(text, "<goal_round>") || !strings.Contains(text, "Round: 1/2") {
		t.Fatalf("first request = %q", text)
	}
	if text := requestText(h.adapter.requests[1]); !strings.Contains(text, "Round: 2/2") {
		t.Fatalf("second request = %q", text)
	}
	// Every admitted round is a goal-sourced user message in the log.
	goalRounds := 0
	for _, event := range h.agent.Session().SnapshotEvents(0, -1) {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			continue
		}
		if message.Source.Kind == goal.SourceKind {
			goalRounds++
		}
	}
	if goalRounds != 2 {
		t.Fatalf("goal rounds in the log = %d", goalRounds)
	}
}

func TestHostPauseAbortsTheLiveTurn(t *testing.T) {
	h := newHarness(t, scriptEntry{hang: true})
	if _, err := h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "pause me", MaxGoalRounds: int64Ptr(3)}); err != nil {
		t.Fatalf("create goal: %v", err)
	}
	// Wait until the round's first model request is in flight (DSH
	// `waitForRequests(adapter, 1)`): the pause then lands inside a live turn.
	if !waitFor(t, 10*time.Second, func() bool { return h.adapter.calls() >= 1 }) {
		t.Fatal("the round never reached the model")
	}
	view := h.current(t)
	if _, err := h.goals.Pause(h.agent, goal.GoalRef{ID: view.ID, Revision: view.Revision}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		current := h.current(t)
		return current != nil && current.Phase == goal.PhasePaused && h.agent.Status() == agent.StatusIdle
	}) {
		t.Fatalf("the pause never settled: %+v (%s)", h.current(t), h.agent.Status())
	}
	kinds := turnEndKinds(h.agent.Session())
	found := false
	for _, kind := range kinds {
		if kind == session.TurnEndAborted {
			found = true
		}
	}
	if !found {
		t.Fatalf("the turn was not aborted: %v", kinds)
	}
	if h.adapter.calls() != 1 {
		t.Fatalf("model calls = %d", h.adapter.calls())
	}
}

func TestMaxTokensDisarmsContinuation(t *testing.T) {
	h := newHarness(t, scriptEntry{text: "cut off", maxTokens: true})
	if _, err := h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "cut off", MaxGoalRounds: int64Ptr(3)}); err != nil {
		t.Fatalf("create goal: %v", err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return h.agent.Status() == agent.StatusIdle && h.adapter.calls() == 1 }) {
		t.Fatal("the first round never settled")
	}
	time.Sleep(50 * time.Millisecond)
	if h.adapter.calls() != 1 {
		t.Fatalf("max-tokens must stop the loop, calls = %d", h.adapter.calls())
	}
	view := h.current(t)
	if view == nil || view.Phase != goal.PhaseActive || view.Activation != goal.Disarmed {
		t.Fatalf("goal = %+v", view)
	}
}

func TestUnloadingTheDriverDisarmsAndCancels(t *testing.T) {
	h := newHarness(t, scriptEntry{hang: true})
	if _, err := h.goals.Create(h.agent, goal.CreateGoalRequest{Objective: "unload me", MaxGoalRounds: int64Ptr(3)}); err != nil {
		t.Fatalf("create goal: %v", err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return h.adapter.calls() >= 1 }) {
		t.Fatal("the round never reached the model")
	}
	if err := h.driver.Dispose(); err != nil {
		t.Fatalf("dispose driver: %v", err)
	}
	if !waitFor(t, 10*time.Second, func() bool { return h.agent.Status() == agent.StatusIdle }) {
		t.Fatalf("the cancelled round never settled: %s", h.agent.Status())
	}
	view := h.current(t)
	if view == nil || view.Activation != goal.Disarmed || view.Phase != goal.PhaseActive {
		t.Fatalf("unload must disarm but keep the phase: %+v", view)
	}
	if h.adapter.calls() != 1 {
		t.Fatalf("unload must not start another round, calls = %d", h.adapter.calls())
	}
}

func TestLoadingTheDriverOverALiveAgentDisarms(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&goal.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	driverHarness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &scriptedAdapter{}
	llmService, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	created, err := driverHarness.Create("disarm-root", &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	goals, _ := cordis.Get(ctx, goal.Key)
	if _, err := goals.Create(created, goal.CreateGoalRequest{Objective: "armed before load", MaxGoalRounds: int64Ptr(2)}); err != nil {
		t.Fatal(err)
	}
	if view, _ := goals.Get(created); view == nil || view.Activation != goal.Armed {
		t.Fatalf("the goal must be armed first: %+v", view)
	}
	if _, err := ctx.Plugin(&goalrounddriver.Plugin{}, nil); err != nil {
		t.Fatalf("driver: %v", err)
	}
	view, err := goals.Get(created)
	if err != nil || view == nil || view.Activation != goal.Disarmed {
		t.Fatalf("loading must disarm: %+v (%v)", view, err)
	}
	time.Sleep(50 * time.Millisecond)
	if adapter.calls() != 0 {
		t.Fatalf("a disarmed goal must not drive, calls = %d", adapter.calls())
	}
}

func int64Ptr(value int64) *int64 { return &value }
