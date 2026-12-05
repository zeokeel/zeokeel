// Port of DSH packages/schedule/schedule/tests/execution.spec.ts.
//
// Real Agent inboxes keep one queued delivery per Host task across a runtime
// restart and a running Goal round.

package schedule

import (
	"context"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/goal/goal"
	goalrounddriver "github.com/zeokeel/zeokeel/packages/goal/goal-round-driver"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// hangingAdapter records requests and answers each only after its release
// channel opens (DSH's `HangingAdapter`).
type hangingAdapter struct {
	mu       sync.Mutex
	requests []*llm.GenerateOptions
	release  chan struct{}
}

// Stream implements llm.LlmAdapter.
func (a *hangingAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.requests = append(a.requests, options)
	release := a.release
	a.mu.Unlock()
	return func(yield func(llm.StreamChunk, error) bool) {
		if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
			return
		}
		if release != nil {
			select {
			case <-release:
			case <-options.Signal.Done():
				yield(llm.StreamChunk{}, options.Signal.Err())
				return
			}
		} else {
			<-options.Signal.Done()
			yield(llm.StreamChunk{}, options.Signal.Err())
			return
		}
		if !yield(llm.TextDeltaChunk(0, "done"), nil) {
			return
		}
		if !yield(llm.BlockEndChunk(0, llm.TextBlock("done")), nil) {
			return
		}
		if !yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil), nil) {
			return
		}
	}
}

// callCount reports how many model calls ran.
func (a *hangingAdapter) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// setRelease replaces the release channel.
func (a *hangingAdapter) setRelease(release chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.release = release
}

// drainRuntime waits for one runtime's time source to settle.
func drainRuntime(t *testing.T, runtime *ScheduleRuntime) {
	t.Helper()
	deadline := stdtime.Now().Add(5 * stdtime.Second)
	stableSince := stdtime.Now()
	for stdtime.Now().Before(deadline) {
		if runtime.time.idleTimer() {
			if stdtime.Since(stableSince) >= 25*stdtime.Millisecond {
				return
			}
		} else {
			stableSince = stdtime.Now()
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	t.Fatal("runtime did not settle")
}

// taskStore is the case-owned task slice the runtime commits into. Every
// access takes its mutex: commits run on the runtime's dispatch goroutine
// while the case reads them from the test goroutine.
type taskStore struct {
	mu      sync.Mutex
	tasks   []ScheduleTask
	commits int
}

// newTaskStore seeds the store.
func newTaskStore(tasks []ScheduleTask) *taskStore {
	return &taskStore{tasks: append([]ScheduleTask{}, tasks...)}
}

// snapshot copies the current tasks.
func (s *taskStore) snapshot() []ScheduleTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ScheduleTask{}, s.tasks...)
}

// commit applies one durable update.
func (s *taskStore) commit(task ScheduleTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commits++
	for index, current := range s.tasks {
		if current.Record.ID == task.Record.ID {
			s.tasks[index] = task
			return nil
		}
	}
	s.tasks = append(s.tasks, task)
	return nil
}

// commitCount reports how many commits ran.
func (s *taskStore) commitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commits
}

// current reads one task.
func (s *taskStore) current(index int) ScheduleTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tasks[index]
}

// update rewrites one task outside a commit (the cases simulate an external
// status change).
func (s *taskStore) update(index int, apply func(*ScheduleTask)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	apply(&s.tasks[index])
}

func TestExecutionRequeuesAStillQueuedDeliveryAfterRestart(t *testing.T) {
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
		flushOnce.Do(func() {
			eventsAtFlush = target.Events()
			close(flushStarted)
		})
		<-releaseFlush
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer releaseOnce.Do(func() { close(releaseFlush) })

	newRuntime := func() *ScheduleRuntime {
		return NewScheduleRuntime(ctx, clock,
			store.snapshot,
			func(work func() error) error { return work() },
			store.commit, func() {}, runtimeLimits,
			func(string) (coreagent.Agent, error) { return agent, nil },
			func() (sessionController, error) { return nil, errNoSessionController })
	}
	runtime := newRuntime()
	defer func() { _ = runtime.Dispose() }()

	runtime.RequestDrive()
	<-flushStarted
	if !runtime.IsExecutionActive(record.ID) {
		t.Fatal("the delivery did not hold its slot")
	}
	inserted := spliceInserted(eventsAtFlush)
	if len(inserted) != 1 {
		t.Fatalf("inserted %d messages", len(inserted))
	}
	clock.Set(mustMillis(t, "2026-09-16T00:00:03.000Z"))
	releaseOnce.Do(func() { close(releaseFlush) })
	if err := runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	if store.commitCount() != 1 {
		t.Fatalf("commits %d", store.commitCount())
	}
	first := store.current(0)
	if first.Status != StatusEnded || first.LastDelivery == nil ||
		first.LastDelivery.MessageID != string(inserted[0].ID) ||
		first.LastDelivery.DeliveredAt != "2026-09-16T00:00:03.000Z" {
		t.Fatalf("unexpected committed task %s", describeTask(first))
	}

	// Past the admission floor, a restarted runtime finds the reminder still
	// queued and requeues that message instead of enqueuing a copy for either
	// the due occurrence or a manual request.
	store.update(0, func(task *ScheduleTask) { task.Status = StatusActive })
	clock.Set(mustMillis(t, "2026-09-16T00:00:03.000Z") + MinDeliveryIntervalMs)
	recovered := newRuntime()
	recovered.RequestDrive()
	drainRuntime(t, recovered)
	if !recovered.IsExecutionActive(record.ID) {
		t.Fatal("the recovered delivery did not hold its slot")
	}
	result, err := recovered.RunNow(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Admitted {
		t.Fatalf("unexpected manual result %+v", result)
	}
	queued := agent.Inbox()
	if got := messageIDs(queued.NextTurn()); len(got) != 1 || got[0] != string(inserted[0].ID) {
		t.Fatalf("the queued message changed: %+v (turns=%d events=%d)", got, turnStarts(agent.Session()), len(agent.Session().Events()))
	}
	if err := recovered.Dispose(); err != nil {
		t.Fatal(err)
	}

	// A failed recovery flush releases the slot, so the next request requeues
	// the same message again.
	failed := newRuntime()
	flushDisposer.Dispose()
	// No durability participant remains, so the recovery flush cannot be
	// acknowledged.
	before := store.commitCount()
	if _, err := failed.RunNow(record.ID); err == nil ||
		!strings.Contains(err.Error(), "did not acknowledge the recovered reminder") {
		t.Fatalf("unexpected recovery failure %v", err)
	}
	if failed.IsExecutionActive(record.ID) {
		t.Fatal("the failed recovery kept its slot")
	}
	// The next durability checkpoint is acknowledged again (DSH's one-shot
	// `flush` mock).
	restored, err := session.OnFlush(ctx, func(context.Context, *session.Session) error {
		<-releaseFlush
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Dispose()
	again, err := failed.RunNow(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again == nil || again.Admitted {
		t.Fatalf("unexpected second manual result %+v", again)
	}
	if !failed.IsExecutionActive(record.ID) {
		t.Fatal("the requeue did not hold its slot")
	}
	if got := messageIDs(agent.Inbox().NextTurn()); len(got) != 1 || got[0] != string(inserted[0].ID) {
		t.Fatalf("the requeued message changed: %+v", got)
	}
	if store.commitCount() != before {
		t.Fatalf("commits %d != %d", store.commitCount(), before)
	}
	if err := failed.Dispose(); err != nil {
		t.Fatal(err)
	}
	_ = ctx
}

func TestExecutionHoldsEveryRecoveredBatchMember(t *testing.T) {
	clock := &fakeClock{now: mustMillis(t, "2026-09-16T00:01:02.000Z")}
	ctx := loopDependencies(t)
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &hangingAdapter{}
	llmService, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := loop.Create("batch-owner", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Stored reminder batch")},
		llm.MessageSource{Kind: "schedule", Raw: []byte(`{"kind":"schedule"}`)})
	if err := agent.Inject(message); err != nil {
		t.Fatal(err)
	}
	receipt := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-15T00:00:01.000Z", DeliveredAt: "2026-09-15T00:00:01.000Z",
		MessageID: string(message.ID), TargetSessionID: string(agent.ID()),
	}
	seeded := []ScheduleTask{}
	for _, id := range []string{"first", "second"} {
		record, err := CreateRRuleScheduleRecord(id, id, id,
			"DTSTART:20260915T000001Z\nRRULE:FREQ=DAILY", mustMillis(t, "2026-09-15T00:00:02.000Z"))
		if err != nil {
			t.Fatal(err)
		}
		seeded = append(seeded, taskValue(t, record,
			ScheduleTarget{Kind: TargetSession, SessionID: string(agent.ID())}, func(task *ScheduleTask) {
				task.LastDelivery = &receipt
				task.DeliveryHistory = ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{
					{ScheduleDeliveryReceipt: receipt, Prompt: stringPtr(record.Prompt)},
				}}
			}))
	}
	claimed := make(chan struct{})
	var claimedOnce sync.Once
	claimDisposer, err := coreagent.OnInboxClaimed(ctx, func(payload coreagent.InboxClaimedPayload) error {
		if payload.Agent == agent && string(payload.Message.ID) == string(message.ID) {
			claimedOnce.Do(func() { close(claimed) })
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer claimDisposer.Dispose()
	// The restored driver takes the shared message before the recovery flush
	// finishes.
	flushDisposer, err := session.OnFlush(ctx, func(context.Context, *session.Session) error {
		<-claimed
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer flushDisposer.Dispose()
	release := make(chan struct{})
	adapter.setRelease(release)
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	store := newTaskStore(seeded)
	runtime := NewScheduleRuntime(ctx, clock,
		store.snapshot,
		func(work func() error) error { return work() },
		store.commit, func() {}, runtimeLimits,
		func(string) (coreagent.Agent, error) { return agent, nil },
		func() (sessionController, error) { return nil, errNoSessionController })
	defer func() { _ = runtime.Dispose() }()

	runtime.RequestDrive()
	waitFor(t, func() bool {
		return runtime.IsExecutionActive("first") && runtime.IsExecutionActive("second") && adapter.callCount() == 1
	})
	if inbox := agent.Inbox(); len(inbox.NextTurn())+len(inbox.NextStep()) != 0 {
		t.Fatalf("the inbox still holds %d messages", len(inbox.NextTurn())+len(inbox.NextStep()))
	}
	if store.commitCount() != 0 {
		t.Fatalf("commits %d", store.commitCount())
	}
	result, err := runtime.RunNow("second")
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Admitted {
		t.Fatalf("unexpected manual result %+v", result)
	}

	releaseOnce.Do(func() { close(release) })
	waitFor(t, func() bool { return store.commitCount() == 2 && adapter.callCount() == 2 })
	tasks := store.snapshot()
	if len(tasks) != 2 || tasks[0].LastDelivery == nil || tasks[1].LastDelivery == nil {
		t.Fatalf("missing receipts %+v", tasks)
	}
	if tasks[0].LastDelivery.MessageID == string(message.ID) {
		t.Fatal("the delivery reused the recovered message identity")
	}
	if tasks[0].LastDelivery.MessageID != tasks[1].LastDelivery.MessageID {
		t.Fatalf("the batch split: %q != %q", tasks[0].LastDelivery.MessageID, tasks[1].LastDelivery.MessageID)
	}
	for _, task := range tasks {
		if task.Record.ScheduledAt != "2026-09-17T00:00:01.000Z" {
			t.Fatalf("unexpected scheduledAt %q", task.Record.ScheduledAt)
		}
	}
	waitFor(t, func() bool { return !runtime.IsExecutionActive("first") && !runtime.IsExecutionActive("second") })
}

func TestExecutionConsolidatesManualRunsBehindAGoalRound(t *testing.T) {
	ctx := loopDependencies(t)
	if _, err := ctx.Plugin(&goal.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	driver, err := ctx.Plugin(&goalrounddriver.Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = driver.Dispose() })
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &hangingAdapter{}
	llmService, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := loop.Create("goal-owner", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	goals, _ := cordis.Get(ctx, goal.Key)
	rounds := int64(2)
	if _, err := goals.Create(agent, goal.CreateGoalRequest{
		Objective: "Keep working while the schedule queues", MaxGoalRounds: &rounds,
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return adapter.callCount() == 1 })
	if agent.Status() != coreagent.StatusRunning {
		t.Fatalf("status %q", agent.Status())
	}
	// A real durability participant acknowledges the reminder.
	if _, err := session.OnFlush(ctx, func(context.Context, *session.Session) error { return nil }); err != nil {
		t.Fatal(err)
	}

	clock := &fakeClock{now: mustMillis(t, "2026-09-16T00:00:00.000Z")}
	record, err := CreateRRuleScheduleRecord("goal-queue", "Queue behind Goal", "Scheduled follow-up",
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	store := newTaskStore([]ScheduleTask{taskValue(t, record,
		ScheduleTarget{Kind: TargetSession, SessionID: string(agent.ID())}, nil)})
	newRuntime := func() *ScheduleRuntime {
		return NewScheduleRuntime(ctx, clock,
			store.snapshot,
			func(work func() error) error { return work() },
			store.commit, func() {}, runtimeLimits,
			func(string) (coreagent.Agent, error) { return agent, nil },
			func() (sessionController, error) { return nil, errNoSessionController })
	}
	runtime := newRuntime()
	defer func() { _ = runtime.Dispose() }()
	first, err := runtime.RunNow(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runtime.RunNow(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Past the admission floor, a restarted runtime finds the reminder still
	// queued behind the running Goal round.
	clock.Set(clock.Now() + MinDeliveryIntervalMs)
	recovered := newRuntime()
	afterRestart, err := recovered.RunNow(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !recovered.IsExecutionActive(record.ID) {
		t.Fatal("the recovered delivery did not hold its slot")
	}
	if err := recovered.Dispose(); err != nil {
		t.Fatal(err)
	}
	if first == nil || !first.Admitted {
		t.Fatalf("first run %+v", first)
	}
	if second == nil || second.Admitted {
		t.Fatalf("second run %+v", second)
	}
	if afterRestart == nil || afterRestart.Admitted {
		t.Fatalf("restarted run %+v", afterRestart)
	}
	if !runtime.IsExecutionActive(record.ID) {
		t.Fatal("the running Goal round did not hold the slot")
	}
	if queued := agent.Inbox().NextTurn(); len(queued) != 1 || queued[0].Source.Kind != "schedule" {
		t.Fatalf("unexpected queued messages %+v", queued)
	}
}
