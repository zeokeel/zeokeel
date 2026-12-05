// Port of DSH packages/schedule/schedule/tests/delivery.spec.ts and
// tests/change-notice.spec.ts.
//
// Both run against a production AgentLoop: the delivery cases prove a reminder
// is durably acknowledged in a real inbox without claiming model execution,
// and the change-notice cases prove a notice never opens a turn of its own.

package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// loopDependencies mounts the standard AgentLoop test dependencies.
func loopDependencies(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	return ctx
}

// spliceInserted lists the messages inserted by `agent/inbox/spliced` events.
func spliceInserted(events []session.SessionEvent) []llm.Message {
	inserted := []llm.Message{}
	for _, event := range events {
		if event.Type != coreagent.EventInboxSpliced {
			continue
		}
		data, err := session.DecodeData[coreagent.InboxSplicedData](event)
		if err != nil {
			continue
		}
		inserted = append(inserted, data.Inserted...)
	}
	return inserted
}

// messageIDs lists message identities.
func messageIDs(messages []llm.Message) []string {
	out := make([]string, 0, len(messages))
	for _, message := range messages {
		out = append(out, string(message.ID))
	}
	return out
}

// hasAssistantMessage reports whether a session recorded a model reply.
func hasAssistantMessage(target *session.Session) bool {
	for _, event := range target.Events() {
		if event.Type == "assistant/message" {
			return true
		}
	}
	return false
}

func TestLoopDeliveryAcknowledgesARealInboxSpliceAfterFlush(t *testing.T) {
	clock := &fakeClock{now: mustMillis(t, "2026-09-16T00:00:02.000Z")}
	ctx := loopDependencies(t)
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := loop.Create("delivery-owner", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Maintenance holds model execution while the production followup still
	// records inbox input.
	releaseMaintenance := make(chan struct{})
	maintenanceEntered := make(chan struct{})
	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := agent.RunMaintenance(func(context.Context) (any, error) {
			close(maintenanceEntered)
			<-releaseMaintenance
			return nil, nil
		})
		maintenanceDone <- err
	}()
	// Maintenance takes the phase synchronously before its job runs, so the
	// observation proves model execution is held.
	<-maintenanceEntered
	defer func() {
		agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		close(releaseMaintenance)
		<-maintenanceDone
	}()

	record, err := CreateRRuleScheduleRecord("receipt", "Inbox only", "Inbox only",
		"DTSTART:20260916T000001Z\nRRULE:FREQ=DAILY;COUNT=1", clock.Now()-2000)
	if err != nil {
		t.Fatal(err)
	}
	store := newTaskStore([]ScheduleTask{taskValue(t, record,
		ScheduleTarget{Kind: TargetSession, SessionID: string(agent.ID())}, nil)})

	flushStarted := make(chan struct{})
	releaseFlush := make(chan struct{})
	var flushOnce, releaseOnce sync.Once
	var eventsAtFlush []session.SessionEvent
	flushDisposer, err := session.OnFlush(ctx, func(_ context.Context, target *session.Session) error {
		eventsAtFlush = target.Events()
		flushOnce.Do(func() { close(flushStarted) })
		<-releaseFlush
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer flushDisposer.Dispose()
	defer releaseOnce.Do(func() { close(releaseFlush) })

	runtime := NewScheduleRuntime(ctx, clock,
		store.snapshot,
		func(work func() error) error { return work() },
		store.commit, func() {}, runtimeLimits,
		func(string) (coreagent.Agent, error) { return agent, nil },
		func() (sessionController, error) { return nil, errNoSessionController })
	defer func() { _ = runtime.Dispose() }()

	runtime.RequestDrive()
	<-flushStarted
	// The Agent activity is captured before flush, and the task holds its
	// admission slot from the enqueue.
	if !runtime.IsExecutionActive(record.ID) {
		t.Fatal("the delivery did not hold its slot")
	}
	inserted := spliceInserted(eventsAtFlush)
	if len(inserted) != 1 {
		t.Fatalf("inserted %d messages", len(inserted))
	}
	if inserted[0].Source.Kind != "schedule" {
		t.Fatalf("unexpected source %q", inserted[0].Source.Kind)
	}
	if got, want := messageIDs(agent.Inbox().NextTurn()), messageIDs(inserted); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("queued %+v != inserted %+v", got, want)
	}
	if store.commitCount() != 0 {
		t.Fatalf("commits %d before the flush resolved", store.commitCount())
	}
	clock.Set(mustMillis(t, "2026-09-16T00:00:03.000Z"))
	releaseOnce.Do(func() { close(releaseFlush) })
	if err := runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	if store.commitCount() != 1 {
		t.Fatalf("commits %d", store.commitCount())
	}
	committed := store.current(0)
	if committed.Status != StatusEnded || committed.LastDelivery == nil {
		t.Fatalf("unexpected committed task %s", describeTask(committed))
	}
	receipt := committed.LastDelivery
	if receipt.ScheduledAt != record.ScheduledAt || receipt.DeliveredAt != "2026-09-16T00:00:03.000Z" ||
		receipt.MessageID != string(inserted[0].ID) || receipt.TargetSessionID != string(agent.ID()) {
		t.Fatalf("unexpected receipt %+v", receipt)
	}
	if got := messageIDs(agent.Inbox().NextTurn()); len(got) != 1 || got[0] != string(inserted[0].ID) {
		t.Fatalf("the queued message changed: %+v", got)
	}
	if hasAssistantMessage(agent.Session()) {
		t.Fatal("the delivery claimed model execution")
	}
}

// replyAdapter answers every request with one text reply after its gate opens.
type replyAdapter struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
	gate     chan struct{}
}

// Stream implements llm.LlmAdapter.
func (a *replyAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	gate := a.gate
	a.mu.Unlock()
	return func(yield func(llm.StreamChunk, error) bool) {
		if gate != nil {
			<-gate
		}
		if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
			return
		}
		if !yield(llm.TextDeltaChunk(0, "ok"), nil) {
			return
		}
		if !yield(llm.BlockEndChunk(0, llm.TextBlock("ok")), nil) {
			return
		}
		if !yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil), nil) {
			return
		}
	}
}

// callCount reports how many model calls ran.
func (a *replyAdapter) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// requestAt reads one recorded request.
func (a *replyAdapter) requestAt(index int) *llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	if index >= len(a.requests) {
		return nil
	}
	return a.requests[index]
}

// setGate replaces the request gate.
func (a *replyAdapter) setGate(gate chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gate = gate
}

// noticeInputs lists the human and Schedule message texts of one request.
func noticeInputs(options *llm.GenerateOptions) []string {
	if options == nil {
		return nil
	}
	out := []string{}
	for _, message := range options.Messages {
		if message.Source.Kind != "user" && message.Source.Kind != "schedule" {
			continue
		}
		parts := make([]string, 0, len(message.Content))
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				parts = append(parts, block.Text)
			}
		}
		out = append(out, strings.Join(parts, ""))
	}
	return out
}

// turnStarts counts one Session's turn openings.
func turnStarts(target *session.Session) int {
	count := 0
	for _, event := range target.Events() {
		if event.Type == session.EventTurnStart {
			count++
		}
	}
	return count
}

// noticeHarness is the Schedule service beside a production AgentLoop.
type noticeHarness struct {
	ctx     cordis.Context
	service *ScheduleService
	adapter *replyAdapter
	agent   coreagent.Agent
	root    string
}

// setupNotices mounts DSH's notice composition.
func setupNotices(t *testing.T) *noticeHarness {
	t.Helper()
	root := t.TempDir()
	ctx := loopDependencies(t)
	if _, err := ctx.Plugin(sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": root + "/sessions", "compression": "none",
	}); err != nil {
		t.Fatal(err)
	}
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	if _, err := hub.Backend.Register("json", storagejson.NewJSONStorageBackend(root+"/schedule-storage")); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	if err := ActivateWith(ctx, ActivateOptions{Clock: SystemClock{}}); err != nil {
		t.Fatal(err)
	}
	service, ok := ctx.Get(Key)
	if !ok || service == nil {
		t.Fatal("the Schedule service did not activate")
	}
	adapter := &replyAdapter{}
	llmService, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := loop.Create("notified", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &noticeHarness{ctx: ctx, service: service, adapter: adapter, agent: agent, root: root}
}

func TestChangeNoticeAddsIdleNoticesToTheFirstStep(t *testing.T) {
	harness := setupNotices(t)
	rrule := "DTSTART:20990101T000000Z\nRRULE:FREQ=DAILY;COUNT=1"
	actor := "actor"
	agentID := string(harness.agent.ID())
	created, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Standup", Prompt: "Prompt", Timing: ScheduleTiming{Kind: KindRRule, RRule: &rrule},
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: agentID},
	}, &actor)
	if err != nil {
		t.Fatal(err)
	}
	active := false
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate, Patch: &SchedulePatch{Active: &active},
	}, nil); err != nil {
		t.Fatal(err)
	}
	inbox := harness.agent.Inbox()
	waitFor(t, func() bool { return len(inbox.NextStep()) == 2 })
	if len(inbox.NextTurn()) != 0 {
		t.Fatalf("the notices opened a turn: %+v", inbox.NextTurn())
	}
	if turns := turnStarts(harness.agent.Session()); turns != 0 {
		t.Fatalf("turns %d", turns)
	}
	if err := harness.agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("Hello")},
		llm.MessageSource{Kind: "user", Raw: json.RawMessage(`{"kind":"user"}`)})); err != nil {
		t.Fatal(err)
	}
	if err := harness.agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if turns := turnStarts(harness.agent.Session()); turns != 1 {
		t.Fatalf("turns %d", turns)
	}
	if harness.adapter.callCount() != 1 {
		t.Fatalf("model calls %d", harness.adapter.callCount())
	}
	inputs := noticeInputs(harness.adapter.requestAt(0))
	if len(inputs) != 3 {
		t.Fatalf("unexpected inputs %+v", inputs)
	}
	if !strings.Contains(inputs[0], "change: created") || !strings.Contains(inputs[1], "change: updated") ||
		inputs[2] != "Hello" {
		t.Fatalf("unexpected inputs %+v", inputs)
	}
}

func TestChangeNoticeAddsOneStepToARunningTurn(t *testing.T) {
	harness := setupNotices(t)
	rrule := "DTSTART:20990101T000000Z\nRRULE:FREQ=DAILY;COUNT=1"
	agentID := string(harness.agent.ID())
	// The Agent created the task itself, so only the later edit notifies it.
	created, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Standup", Prompt: "Prompt", Timing: ScheduleTiming{Kind: KindRRule, RRule: &rrule},
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: agentID},
	}, &agentID)
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	var gateOnce sync.Once
	harness.adapter.setGate(gate)
	t.Cleanup(func() { gateOnce.Do(func() { close(gate) }) })
	if err := harness.agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("Hello")},
		llm.MessageSource{Kind: "user", Raw: json.RawMessage(`{"kind":"user"}`)})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return harness.adapter.callCount() == 1 })
	title := "Renamed"
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
	}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(harness.agent.Inbox().NextStep()) == 1 })
	gateOnce.Do(func() { close(gate) })
	if err := harness.agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if turns := turnStarts(harness.agent.Session()); turns != 1 {
		t.Fatalf("turns %d", turns)
	}
	if harness.adapter.callCount() != 2 {
		t.Fatalf("model calls %d", harness.adapter.callCount())
	}
	inputs := noticeInputs(harness.adapter.requestAt(1))
	if len(inputs) != 2 || inputs[0] != "Hello" || !strings.Contains(inputs[1], "change: updated") {
		t.Fatalf("unexpected inputs %+v", inputs)
	}
}

// ensure the standard time import stays available for the fixture helpers.
var _ = stdtime.Millisecond
