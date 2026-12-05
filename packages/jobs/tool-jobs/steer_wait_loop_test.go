// Port of DSH packages/jobs/tool-jobs/tests/steer-wait.spec.ts — the
// `next-step input during a background result wait` cases that need a running
// agent loop (the tool-level contracts are in released_wait_test.go).
//
// The model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `tests/scripted-adapter.ts`); the loop, the job registry, the tool pipeline
// and the plugin are real. DSH spies on `ctx.jobs.wait` with `vi.spyOn`; the
// Go harness keeps that observation point in the registry double
// (`spyHooks`/`spyRegistry`, see harness_test.go) because a method cannot be
// replaced on a Go interface value.

package tooljobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// steerWorld is DSH's `setup(build?)`: the real spine, the loop, the job
// registry behind the wait spy, and the plugin at `quiet` delivery.
type steerWorld struct {
	t       *testing.T
	ctx     cordis.Context
	hooks   *spyHooks
	jobs    jobs.JobRegistry
	harness *agentlooptestkit.Harness
	adapter *agentlooptestkit.MockAdapter
	agent   coreagent.Agent
	// released receives one token per dispatched wait that returned (DSH's
	// `released` promise, counted).
	released chan struct{}
}

func newSteerWorld(t *testing.T) *steerWorld {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	t.Cleanup(settleAllProducers)
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	hooks := &spyHooks{}
	released := make(chan struct{}, 8)
	_, err = mountPlugin(ctx, pluginFunc{name: "jobs-local", fn: func(c cordis.Context) error {
		config, err := schemastery.Parse[jobslocal.Config](jobslocal.ConfigSchema, map[string]any{})
		if err != nil {
			return err
		}
		local, err := jobslocal.New(c, config)
		if err != nil {
			return err
		}
		_, err = jobs.Provide(c, &spyRegistry{JobRegistry: local, local: local, hooks: hooks})
		return err
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(ctx, jobs.Key)
	if _, err := mountPlugin(ctx, &Plugin{}, map[string]any{"completionDelivery": "quiet"}); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter()
	runtime, _ := cordis.Get(ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("steer-wait"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &steerWorld{t: t, ctx: ctx, hooks: hooks, jobs: registry, harness: harness, adapter: adapter, agent: agent, released: released}
	hooks.mu.Lock()
	hooks.afterWait = func() {
		select {
		case released <- struct{}{}:
		default:
		}
	}
	hooks.mu.Unlock()
	return w
}

// start starts one gated producer owned by the created Agent.
func (w *steerWorld) start(outcome chan jobs.JobOutcome, cancel func(reason string) error) (jobs.JobID, *producer) {
	w.t.Helper()
	p := newProducer(producerOptions{label: "gated producer", owner: w.agent, cancel: func(_ *producer, reason string) error {
		if cancel != nil {
			if err := cancel(reason); err != nil {
				return err
			}
		}
		select {
		case outcome <- jobs.JobOutcome{Status: jobs.StatusKilled}:
		default:
		}
		return nil
	}})
	id, err := w.jobs.Start(p.spec)
	if err != nil {
		w.t.Fatal(err)
	}
	return id, p
}

// followup queues one user message without waiting.
func (w *steerWorld) followup(text string) llm.Message {
	w.t.Helper()
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
	if err := w.agent.Followup(message); err != nil {
		w.t.Fatal(err)
	}
	return message
}

// waitIdle blocks until the agent settles.
func (w *steerWorld) waitIdle() {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := w.agent.WhenIdle(ctx); err != nil {
		w.t.Fatalf("agent did not become idle: %v", err)
	}
}

// awaitWait blocks until n waits were dispatched.
func (w *steerWorld) awaitWait(n int) {
	w.t.Helper()
	eventually(w.t, "the wait to register", func() bool { return w.hooks.waitCount() >= n })
}

// requests renders one recorded request's messages as JSON.
func (w *steerWorld) request(index int) string {
	w.t.Helper()
	requests := w.adapter.Requests()
	if index >= len(requests) {
		w.t.Fatalf("no request #%d (have %d)", index, len(requests))
	}
	encoded, err := json.Marshal(requests[index].Messages)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(encoded)
}

// events is `agent.session.snapshotEvents()`.
func (w *steerWorld) events() []session.SessionEvent {
	return w.agent.Session().SnapshotEvents(0, -1)
}

// findEvent returns the first event of type and whether it was found.
func findEvent(events []session.SessionEvent, eventType string) (session.SessionEvent, bool) {
	for _, event := range events {
		if event.Type == eventType {
			return event, true
		}
	}
	return session.SessionEvent{}, false
}

func countEvents(events []session.SessionEvent, eventType string) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

// TestSteerWaitReleasesARegisteredWaitBeforeProducerSettlementAndAdmitsSteering
// is DSH's `releases a registered wait before producer settlement and admits
// steering after step end`.
func TestSteerWaitReleasesARegisteredWaitBeforeProducerSettlementAndAdmitsSteering(t *testing.T) {
	w := newSteerWorld(t)
	outcome := make(chan jobs.JobOutcome, 1)
	cancelled := false
	id, p := w.start(outcome, func(string) error { cancelled = true; return nil })
	p.append("ready output\n", "")
	w.adapter.AppendScript(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("wait", "job_output", map[string]any{"job_id": string(id), "wait": true, "timeout_ms": 600000}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("input handled")),
	)
	w.followup("start")
	w.awaitWait(1)
	if view, _ := w.jobs.Get(id, agentOwner(w.agent)); view.Status != jobs.StatusRunning {
		t.Fatalf("status = %s", view.Status)
	}
	if got := len(w.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}

	steer := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("UNIQUE_STEER_5965")}, llm.MessageSource{Kind: llm.SourceUser})
	if err := w.agent.Steer(steer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.released:
	case <-time.After(5 * time.Second):
		t.Fatal("the steering input did not release the wait")
	}
	w.waitIdle()

	if view, _ := w.jobs.Get(id, agentOwner(w.agent)); view.Status != jobs.StatusRunning {
		t.Fatalf("status = %s", view.Status)
	}
	if cancelled {
		t.Fatal("the producer was cancelled")
	}
	if got := len(w.adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	request := w.request(1)
	if !strings.Contains(request, "UNIQUE_STEER_5965") {
		t.Fatalf("steering missing: %s", request)
	}
	if !strings.Contains(request, "ready output\\n[status: running, user steered]") {
		t.Fatalf("released read missing: %s", request)
	}
	events := w.events()
	spliced, ok := findEvent(events, coreagent.EventInboxSpliced)
	if !ok {
		t.Fatal("no agent/inbox/spliced event")
	}
	result, ok := findEvent(events, session.EventToolResult)
	if !ok {
		t.Fatal("no tool/result event")
	}
	end, ok := findEvent(events, session.EventStepEnd)
	if !ok {
		t.Fatal("no step/end event")
	}
	var admitted session.SessionEvent
	admittedOK := false
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err == nil && message.ID == steer.ID {
			admitted, admittedOK = event, true
			break
		}
	}
	if !admittedOK {
		t.Fatal("the steering input was never admitted")
	}
	if !(spliced.Seq < result.Seq && result.Seq < end.Seq && end.Seq < admitted.Seq) {
		t.Fatalf("order spliced=%d result=%d end=%d admitted=%d", spliced.Seq, result.Seq, end.Seq, admitted.Seq)
	}
	if got := countEvents(events, session.EventTurnStart); got != 1 {
		t.Fatalf("turns = %d", got)
	}

	settled := make(chan jobs.JobEvent, 1)
	owner := w.agent.ID()
	unsubscribe := w.jobs.Events().Subscribe(jobs.JobEventFilter{Owner: &owner}, func(event jobs.JobEvent) {
		if event.Type == jobs.EventSettled {
			select {
			case settled <- event:
			default:
			}
		}
	})
	defer unsubscribe()
	p.settle(completed("exit code: 0", "final output"))
	select {
	case event := <-settled:
		if event.Awaited {
			t.Fatal("the settlement was reported as awaited")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job never settled")
	}
	// The settlement's notice carries the result inline, so the registry has
	// nothing left to hand out. Go dispatches listeners per registration order
	// without DSH's microtask guarantee, so the notice is observed eventually.
	eventually(t, "the completion notice", func() bool { return len(w.agent.Inbox().NextStep()) == 1 })
	next := w.agent.Inbox().NextStep()
	encoded, _ := json.Marshal(next[0].Content)
	if !strings.Contains(string(encoded), "Output:\\nfinal output") {
		t.Fatalf("notice = %s", encoded)
	}
	read, err := w.jobs.Read(id, agentOwner(w.agent))
	if err != nil {
		t.Fatal(err)
	}
	if read.Result != nil {
		t.Fatalf("result was handed out twice: %v", *read.Result)
	}
}

// TestSteerWaitDoesNotReleaseAWaitForNextTurnQueueInput is DSH's `does not
// release a wait for next-turn queue input`.
func TestSteerWaitDoesNotReleaseAWaitForNextTurnQueueInput(t *testing.T) {
	w := newSteerWorld(t)
	outcome := make(chan jobs.JobOutcome, 1)
	cancelled := false
	id, p := w.start(outcome, func(string) error { cancelled = true; return nil })
	w.adapter.AppendScript(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("wait", "job_output", map[string]any{"job_id": string(id), "wait": true}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("original done")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("queued handled")),
	)
	w.followup("start")
	w.awaitWait(1)
	w.followup("UNIQUE_QUEUE_5965")
	// A next-turn queue input is not a next-step release: the wait stays live.
	select {
	case <-time.After(30 * time.Millisecond):
	case <-w.released:
		t.Fatal("the queue input released the wait")
	}
	if got := len(w.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	p.settle(completed("", ""))
	w.waitIdle()
	if strings.Contains(w.request(1), "UNIQUE_QUEUE_5965") {
		t.Fatalf("queue input admitted in the same turn: %s", w.request(1))
	}
	if !strings.Contains(w.request(2), "UNIQUE_QUEUE_5965") {
		t.Fatalf("queue input never admitted: %s", w.request(2))
	}
	if got := countEvents(w.events(), session.EventTurnStart); got != 2 {
		t.Fatalf("turns = %d", got)
	}
	if cancelled {
		t.Fatal("the producer was cancelled")
	}
}

// agentOwner adapts an Agent to the registry's caller argument.
func agentOwner(a coreagent.Agent) *session.SessionID {
	id := a.ID()
	return &id
}

// toolsService is the root tools service for the parallel-wait case.
func (w *steerWorld) toolsService() *tools.ToolsService {
	service, _ := cordis.Get(w.ctx, tools.Key)
	return service
}

// batchToolCalls is one assistant response carrying several tool calls, as
// DSH's spec builds by re-indexing three `toolCallChunks` lists.
func batchToolCalls(calls ...struct {
	id   string
	name string
	args map[string]any
}) []llm.StreamChunk {
	chunks := []llm.StreamChunk{}
	for index, call := range calls {
		encoded, err := json.Marshal(call.args)
		if err != nil {
			panic(err)
		}
		arguments := string(encoded)
		id := llm.ToolCallID(call.id)
		name := call.name
		chunks = append(chunks,
			llm.BlockStartChunk(index, llm.BlockToolCall),
			llm.ToolCallDeltaChunk(index, id, &name, arguments),
			llm.BlockEndChunk(index, llm.ToolCallBlock(id, name, arguments)),
		)
	}
	return append(chunks,
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
}

// TestSteerWaitReleasesBothParallelWaitsButDrainsOrdinaryWork is DSH's
// `releases both parallel waits but drains ordinary work before admitting
// edited input`.
func TestSteerWaitReleasesBothParallelWaitsButDrainsOrdinaryWork(t *testing.T) {
	w := newSteerWorld(t)
	outcome := make(chan jobs.JobOutcome, 1)
	cancelled := false
	id, _ := w.start(outcome, func(string) error { cancelled = true; return nil })

	// The job tool is concurrency safe for this Agent, so the two waits run as
	// siblings of the ordinary call.
	service := w.toolsService()
	definition, err := service.Get("job_output", scope.ScopeOf(w.agent.Ctx()))
	if err != nil || definition == nil {
		t.Fatalf("job_output definition: %v", err)
	}
	concurrent := *definition
	concurrent.IsConcurrencySafe = func(json.RawMessage) bool { return true }
	if _, err := service.Register(w.agent.Ctx(), &concurrent); err != nil {
		t.Fatal(err)
	}
	entered := make(chan context.Context, 1)
	drain := make(chan struct{})
	ordinary, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: "ordinary", Description: "gated execution", Parameters: tools.ParameterSchemaSpec{},
		IsConcurrencySafe: func(map[string]any) bool { return true },
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			select {
			case entered <- exec.Signal:
			default:
			}
			<-drain
			return []llm.ContentBlock{llm.TextBlock("ordinary actual result")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register(w.ctx, ordinary); err != nil {
		t.Fatal(err)
	}

	w.adapter.AppendScript(
		agentlooptestkit.ChunksEntry(batchToolCalls(
			struct {
				id   string
				name string
				args map[string]any
			}{"wait-a", "job_output", map[string]any{"job_id": string(id), "wait": true}},
			struct {
				id   string
				name string
				args map[string]any
			}{"wait-b", "job_output", map[string]any{"job_id": string(id), "wait": true}},
			struct {
				id   string
				name string
				args map[string]any
			}{"ordinary", "ordinary", map[string]any{}},
		)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("both inputs handled")),
	)
	defer close(drain)
	w.followup("start")
	signal := <-entered
	w.awaitWait(2)

	withdrawn := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("WITHDRAWN")}, llm.MessageSource{Kind: llm.SourceUser})
	edited := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("ORIGINAL_EDIT")}, llm.MessageSource{Kind: llm.SourceUser})
	replacement := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("EDITED_INPUT")}, llm.MessageSource{Kind: llm.SourceUser})
	second := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("SECOND_STEER")}, llm.MessageSource{Kind: llm.SourceUser})
	if err := w.agent.Steer(withdrawn); err != nil {
		t.Fatal(err)
	}
	if _, err := w.agent.Inbox().Remove(withdrawn.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.agent.Steer(edited); err != nil {
		t.Fatal(err)
	}
	if _, err := w.agent.Inbox().Replace(edited.ID, replacement); err != nil {
		t.Fatal(err)
	}
	if err := w.agent.Steer(second); err != nil {
		t.Fatal(err)
	}
	if err := w.agent.Steer(replacement); err == nil || !strings.Contains(err.Error(), "already pending") {
		t.Fatalf("steering a pending replacement = %v", err)
	}
	// Both released waits end as cancellations; only the tool swallows them.
	for count := 0; count < 2; count++ {
		select {
		case <-w.released:
		case <-time.After(5 * time.Second):
			t.Fatal("the parallel waits were not released")
		}
	}
	if signal.Err() != nil {
		t.Fatalf("the ordinary call was aborted: %v", signal.Err())
	}
	if got := len(w.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if view, _ := w.jobs.Get(id, agentOwner(w.agent)); view.Status != jobs.StatusRunning {
		t.Fatalf("status = %s", view.Status)
	}

	drain <- struct{}{}
	w.waitIdle()
	request := w.request(1)
	for _, want := range []string{"ordinary actual result", "EDITED_INPUT", "SECOND_STEER"} {
		if !strings.Contains(request, want) {
			t.Fatalf("%q missing: %s", want, request)
		}
	}
	for _, absent := range []string{"WITHDRAWN", "ORIGINAL_EDIT"} {
		if strings.Contains(request, absent) {
			t.Fatalf("%q admitted: %s", absent, request)
		}
	}
	events := w.events()
	if got := countEvents(events, session.EventToolResult); got != 3 {
		t.Fatalf("tool results = %d", got)
	}
	admitted := 0
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		if message, err := session.DecodeData[llm.Message](event); err == nil && message.ID == replacement.ID {
			admitted++
		}
	}
	if admitted != 1 {
		t.Fatalf("replacement admissions = %d", admitted)
	}
	if cancelled {
		t.Fatal("the producer was cancelled")
	}
}
