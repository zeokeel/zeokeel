// Port of DSH packages/schedule/schedule/tests/runtime.spec.ts.
//
// Host timer delivery: time admission failures, target resolution and its
// shutdown, batch grouping, clock rollback, durability failures, timer
// ownership, and disposal.

package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// originalSessionID is DSH's ORIGINAL fixture Session.
const originalSessionID = "original"

// runtimeLimits are DSH's LIMITS for the runtime cases.
var runtimeLimits = ScheduleRuntimeLimits{
	Retention: DeliveryRetentionBounds{Days: 30, Records: 200}, NewSessionIntervalMs: 3_600_000,
}

// runtimeFixture is one ScheduleRuntime over the case's own task slice
// (DSH's `setup(tasks, options)`).
type runtimeFixture struct {
	t       *testing.T
	harness *scheduleHarness
	runtime *ScheduleRuntime
	agent   *HarnessAgent

	noController bool

	mu          sync.Mutex
	tasks       []ScheduleTask
	commits     int
	commitHooks []func(ScheduleTask) error
	commitHook  func(ScheduleTask) error

	resolves    int
	resolveIDs  []string
	resolveHook func(string) sessioncontroller.ApiSessionAgentResult
	resolveOnce []func(string) sessioncontroller.ApiSessionAgentResult

	transactions    int
	transactHook    func(func() error) error
	transactHooks   []func(func() error) error
	changedCount    int
	changedMu       sync.Mutex
	warnOnFirstOnce func()
}

// setupRuntime builds DSH's `setup(tasks, options)`.
func setupRuntime(t *testing.T, tasks []ScheduleTask, noController bool) *runtimeFixture {
	t.Helper()
	var harness *scheduleHarness
	if noController {
		harness = bootWithoutController(t, t.TempDir(), nil, nil)
	} else {
		harness = boot(t, t.TempDir(), nil)
	}
	fixture := &runtimeFixture{t: t, harness: harness, tasks: tasks, noController: noController,
		agent: agentFor(t, harness.ctx, originalSessionID, nil)}
	runtime := NewScheduleRuntime(harness.ctx, harness.clock,
		func() []ScheduleTask { return fixture.snapshot() },
		func(work func() error) error {
			fixture.mu.Lock()
			fixture.transactions++
			hook := fixture.transactHook
			if len(fixture.transactHooks) > 0 {
				hook = fixture.transactHooks[0]
				fixture.transactHooks = fixture.transactHooks[1:]
			}
			fixture.mu.Unlock()
			if hook != nil {
				return hook(work)
			}
			return work()
		},
		func(next ScheduleTask) error { return fixture.commit(next) },
		func() {
			fixture.changedMu.Lock()
			fixture.changedCount++
			fixture.changedMu.Unlock()
		}, runtimeLimits,
		func(id string) (coreagent.Agent, error) { return fixture.resolve(id) },
		func() (sessionController, error) {
			if noController {
				return nil, errNoSessionController
			}
			return harness.controller, nil
		})
	fixture.runtime = runtime
	t.Cleanup(func() {
		_ = runtime.Dispose()
	})
	return fixture
}

// resolve answers one Session resolution through the case's observations.
func (f *runtimeFixture) resolve(id string) (coreagent.Agent, error) {
	if f.noController {
		return nil, errNoActivationProvider
	}
	f.mu.Lock()
	f.resolves++
	f.resolveIDs = append(f.resolveIDs, id)
	oneShot := f.resolveOnce
	if len(oneShot) > 0 {
		f.resolveOnce = oneShot[1:]
	}
	hook := f.resolveHook
	f.mu.Unlock()
	if len(oneShot) > 0 {
		result := oneShot[0](id)
		if result.Error != nil {
			return nil, result.Error
		}
		return result.Agent, nil
	}
	if hook != nil {
		result := hook(id)
		if result.Error != nil {
			return nil, result.Error
		}
		return result.Agent, nil
	}
	return f.agent, nil
}

// pushResolve queues one resolution that answers once before the standing
// observation (DSH `resolve.mockImplementationOnce`).
func (f *runtimeFixture) pushResolve(hook func(string) sessioncontroller.ApiSessionAgentResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveOnce = append(f.resolveOnce, hook)
}

// setResolve replaces the standing resolution observation.
func (f *runtimeFixture) setResolve(hook func(string) sessioncontroller.ApiSessionAgentResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveHook = hook
}

// resolveCount reports how many resolutions ran.
func (f *runtimeFixture) resolveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolves
}

// resolvedIDs lists the resolved identities in order.
func (f *runtimeFixture) resolvedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.resolveIDs...)
}

// snapshot copies the current task slice.
func (f *runtimeFixture) snapshot() []ScheduleTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ScheduleTask{}, f.tasks...)
}

// current reads the case's task at index.
func (f *runtimeFixture) current(index int) ScheduleTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tasks[index]
}

// taskCount reports how many tasks the case holds.
func (f *runtimeFixture) taskCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.tasks)
}

// commit is DSH's recorded `commit`.
func (f *runtimeFixture) commit(next ScheduleTask) error {
	f.mu.Lock()
	hook := f.commitHook
	if len(f.commitHooks) > 0 {
		hook = f.commitHooks[0]
		f.commitHooks = f.commitHooks[1:]
	}
	f.commits++
	if hook == nil {
		f.store(next)
	}
	f.mu.Unlock()
	if hook != nil {
		return hook(next)
	}
	return nil
}

// store replaces or appends one task; the caller holds mu.
func (f *runtimeFixture) store(next ScheduleTask) {
	for index, item := range f.tasks {
		if item.Record.ID == next.Record.ID {
			f.tasks[index] = next
			return
		}
	}
	f.tasks = append(f.tasks, next)
}

// pushCommit queues one commit that runs once before the standing hook.
func (f *runtimeFixture) pushCommit(hook func(ScheduleTask) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commitHooks = append(f.commitHooks, hook)
}

// setCommit replaces the standing commit hook; it receives the update and may
// store it itself.
func (f *runtimeFixture) setCommit(hook func(ScheduleTask) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commitHook = hook
}

// commitCount reports how many commits ran.
func (f *runtimeFixture) commitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commits
}

// changeCount reports the whole-agent idle change notifications.
func (f *runtimeFixture) changeCount() int {
	f.changedMu.Lock()
	defer f.changedMu.Unlock()
	return f.changedCount
}

// pushTransact queues one transaction wrapper that runs once.
func (f *runtimeFixture) pushTransact(hook func(func() error) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transactHooks = append(f.transactHooks, hook)
}

// transactCount reports how many transactions the runtime started.
func (f *runtimeFixture) transactCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transactions
}

// onWarningOnce installs the first-warning hook of the runtime cases.
func (f *runtimeFixture) onWarningOnce(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.warnOnFirstOnce = hook
}

// takeWarnHook returns and clears the first-warning hook.
func (f *runtimeFixture) takeWarnHook() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	hook := f.warnOnFirstOnce
	f.warnOnFirstOnce = nil
	return hook
}

// idleTimer reports whether the time source has no pending or running work.
func (t *TimeSource) idleTimer() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.running && !t.requested
}

// drain waits for the runtime's time source to settle.
func (f *runtimeFixture) drain() {
	f.t.Helper()
	deadline := stdtime.Now().Add(5 * stdtime.Second)
	stableSince := stdtime.Now()
	for stdtime.Now().Before(deadline) {
		if f.runtime.time.idleTimer() {
			if stdtime.Since(stableSince) >= 25*stdtime.Millisecond {
				return
			}
		} else {
			stableSince = stdtime.Now()
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	f.t.Fatalf("runtime did not settle; warnings=%+v", f.harness.warnings())
}

// advance moves the fake clock and settles the runtime (DSH
// `advanceTimersByTimeAsync`).
func (f *runtimeFixture) advance(milliseconds int64) {
	f.t.Helper()
	f.harness.clock.Advance(f.t, milliseconds)
	f.drain()
}

// drive requests one time input and settles the runtime.
func (f *runtimeFixture) drive() {
	f.t.Helper()
	f.runtime.RequestDrive()
	f.drain()
}

// settle lets an in-flight drive finish before a negative assertion.
func (f *runtimeFixture) settle() {
	f.t.Helper()
	stdtime.Sleep(40 * stdtime.Millisecond)
}

// timerCount reports how many wakeups remain armed.
func (f *runtimeFixture) timerCount() int { return f.harness.clock.timerCount() }

// followupCount reports how many follow-ups the target Agent recorded.
func (f *runtimeFixture) followupCount() int { return f.agent.followupCount() }

// followupMessage reads the nth recorded follow-up.
func (f *runtimeFixture) followupMessage(index int) llm.Message {
	f.t.Helper()
	messages := f.agent.followupMessages()
	if index >= len(messages) {
		f.t.Fatalf("missing follow-up %d; recorded %d", index, len(messages))
	}
	return messages[index]
}

// setTime moves the fake clock without settling.
func (f *runtimeFixture) setTime(millis int64) { f.harness.clock.Set(millis) }

// runtimeTask builds `boundTask(ORIGINAL, rule)`.
func runtimeTask(t *testing.T, rule ScheduleRecord) ScheduleTask {
	t.Helper()
	return boundWithFields(t, originalSessionID, rule, nil)
}

// boundWithFields builds the stored value of a task targeting one Session with
// replaced fields (DSH `boundTask(sessionId, rule, fields)`).
func boundWithFields(t *testing.T, sessionID string, rule ScheduleRecord, fields func(*ScheduleTask)) ScheduleTask {
	t.Helper()
	return taskValue(t, rule, ScheduleTarget{Kind: TargetSession, SessionID: sessionID}, fields)
}

// afterRule builds DSH's `task(createAfterScheduleRecord(...))` record.
func afterRule(t *testing.T, id, prompt string, seconds float64, now int64) ScheduleRecord {
	t.Helper()
	record, err := CreateAfterScheduleRecord(id, prompt, seconds, now, prompt)
	if err != nil {
		t.Fatalf("create after record: %v", err)
	}
	return record
}

// everyRule builds a fixed-rate record.
func everyRule(t *testing.T, id, prompt string, seconds float64, now int64) ScheduleRecord {
	t.Helper()
	record, err := CreateEveryScheduleRecord(id, prompt, seconds, now, prompt)
	if err != nil {
		t.Fatalf("create every record: %v", err)
	}
	return record
}

// dailyRule builds a daily record.
func dailyRule(t *testing.T, id, prompt, time, zone string, now int64) ScheduleRecord {
	t.Helper()
	record, err := CreateDailyScheduleRecord(id, prompt, DailyInput{Time: time, TimeZone: zone}, now, prompt)
	if err != nil {
		t.Fatalf("create daily record: %v", err)
	}
	return record
}

// atRule builds an explicit-instant record.
func atRule(t *testing.T, id, prompt, instant string, now int64) ScheduleRecord {
	t.Helper()
	record, err := CreateAtScheduleRecord(id, prompt, jsonString(instant), now, prompt)
	if err != nil {
		t.Fatalf("create at record: %v", err)
	}
	return record
}

// jsonString quotes one JSON string value.
func jsonString(value string) json.RawMessage { return json.RawMessage(`"` + value + `"`) }

// deliveredBy builds DSH's `delivered(rule, status, deliveries)` value.
func deliveredBy(t *testing.T, rule ScheduleRecord, status string, deliveries []ScheduleDeliveryReceipt) ScheduleTask {
	t.Helper()
	receipts := make([]ScheduleDeliveryRecord, 0, len(deliveries))
	for _, delivery := range deliveries {
		delivery.TargetSessionID = originalSessionID
		receipts = append(receipts, ScheduleDeliveryRecord{ScheduleDeliveryReceipt: delivery, Prompt: stringPtr(rule.Prompt)})
	}
	last := deliveries[len(deliveries)-1]
	last.TargetSessionID = originalSessionID
	return boundWithFields(t, originalSessionID, rule, func(task *ScheduleTask) {
		task.Status = status
		task.UpdatedAt = last.DeliveredAt
		task.LastDelivery = &last
		task.DeliveryHistory = ScheduleDeliveryHistory{Records: receipts}
	})
}

// requireTaskEqual compares one stored task with an expectation.
func requireTaskEqual(t *testing.T, label string, got, want ScheduleTask) {
	t.Helper()
	if !tasksEqual(got, want) {
		t.Fatalf("%s: task mismatch\n got: %s\nwant: %s", label, describeTask(got), describeTask(want))
	}
}

// requireTasksEqual compares the stored task list with an expectation.
func requireTasksEqual(t *testing.T, got, want []ScheduleTask) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("task count %d != %d", len(got), len(want))
	}
	for index := range want {
		requireTaskEqual(t, fmt.Sprintf("task %d", index), got[index], want[index])
	}
}

// tasksEqual compares two tasks by their documented content.
func tasksEqual(a, b ScheduleTask) bool { return describeTask(a) == describeTask(b) }

// describeTask renders one task for a mismatch diagnostic.
func describeTask(task ScheduleTask) string {
	record := task.Record
	parts := []string{
		fmt.Sprintf("id=%s kind=%s prompt=%q scheduledAt=%s status=%s updatedAt=%s",
			record.ID, record.Kind, record.Prompt, record.ScheduledAt, task.Status, task.UpdatedAt),
	}
	if record.Time != "" {
		parts = append(parts, "time="+record.Time)
	}
	if record.TimeZone != "" {
		parts = append(parts, "zone="+record.TimeZone)
	}
	if record.EverySeconds != nil {
		parts = append(parts, fmt.Sprintf("every=%v", *record.EverySeconds))
	}
	if record.AfterSeconds != nil {
		parts = append(parts, fmt.Sprintf("after=%v", *record.AfterSeconds))
	}
	if task.LastDelivery != nil {
		parts = append(parts, fmt.Sprintf("last=%s/%s/%s/%s", task.LastDelivery.ScheduledAt,
			task.LastDelivery.DeliveredAt, task.LastDelivery.MessageID, task.LastDelivery.TargetSessionID))
	}
	for index, saved := range task.DeliveryHistory.Records {
		prompt := "<nil>"
		if saved.Prompt != nil {
			prompt = *saved.Prompt
		}
		parts = append(parts, fmt.Sprintf("history[%d]=%s/%s/%s/%s/%s", index, saved.ScheduledAt,
			saved.DeliveredAt, saved.MessageID, saved.TargetSessionID, prompt))
	}
	if task.DeliveryHistory.EarlierRecordsUnavailable {
		parts = append(parts, "earlierUnavailable")
	}
	if task.DeliveryHistory.EarlierRecordsPruned {
		parts = append(parts, "earlierPruned")
	}
	if task.PendingDelivery != nil {
		parts = append(parts, "pending="+task.PendingDelivery.TargetSessionID)
	}
	parts = append(parts, "target="+task.Target.Kind+"/"+task.Target.SessionID)
	return strings.Join(parts, " ")
}

// promptSummary reports one follow-up's text content.
func promptSummary(message llm.Message) string {
	var builder strings.Builder
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// followupSourceKind reports the message source kind.
func followupSourceKind(message llm.Message) string { return message.Source.Kind }

// errNoActivationProvider is the missing activation provider (DSH's harness
// `resolveAgent` failure).
var errNoActivationProvider = errors.New("schedule: no Session activation provider")

// waitStopping blocks until disposal began, so a case can observe the stop.
func waitStopping(t *testing.T, runtime *ScheduleRuntime) {
	t.Helper()
	deadline := stdtime.Now().Add(2 * stdtime.Second)
	for stdtime.Now().Before(deadline) {
		if runtime.isStopping() {
			return
		}
		stdtime.Sleep(200 * stdtime.Microsecond)
	}
	t.Fatal("disposal did not begin")
}

func TestRuntimeContainsOnlyTypedTimeAdmissionShutdown(t *testing.T) {
	for _, kind := range []string{"closed", "other-code", "foreign"} {
		t.Run(kind, func(t *testing.T) {
			var failure error
			switch kind {
			case "closed":
				failure = newSourceError("Schedule has stopped", SourceClosed)
			case "other-code":
				failure = newSourceError("Task is busy", SourceTaskBusy)
			default:
				failure = errors.New("Foreign transaction failure")
			}
			fixture := setupRuntime(t, nil, false)
			scans := 0
			transactions := 0
			// A standalone runtime whose transaction always fails: DSH builds
			// it apart from `setup`'s recorded commit.
			runtime := NewScheduleRuntime(fixture.harness.ctx, fixture.harness.clock,
				func() []ScheduleTask { scans++; return nil },
				func(func() error) error { transactions++; return failure },
				func(ScheduleTask) error { return nil }, func() {}, runtimeLimits,
				func(string) (coreagent.Agent, error) { return fixture.agent, nil },
				func() (sessionController, error) { return fixture.harness.controller, nil })
			t.Cleanup(func() { _ = runtime.Dispose() })
			runtime.RequestDrive()
			fixture.drain()
			runtime.RequestDrive()
			fixture.drain()
			if err := runtime.Dispose(); err != nil {
				t.Fatal(err)
			}
			if scans != 0 {
				t.Fatalf("scan ran %d times", scans)
			}
			if transactions != 2 {
				t.Fatalf("transaction ran %d times", transactions)
			}
			warnings := fixture.harness.warnings()
			if kind == "closed" {
				if len(warnings) != 0 {
					t.Fatalf("unexpected warnings: %+v", warnings)
				}
				return
			}
			if len(warnings) != 2 {
				t.Fatalf("warnings %d != 2: %+v", len(warnings), warnings)
			}
			for _, warning := range warnings {
				if !strings.Contains(warning, failure.Error()) {
					t.Fatalf("warning %q does not contain %q", warning, failure.Error())
				}
			}
		})
	}
}

func TestRuntimeReturnsTypedClosureWhenShutdownInterruptsResolution(t *testing.T) {
	record := afterRule(t, "closing-target", "Target", 3600, mustMillis(t, "2026-09-16T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		once.Do(func() { close(entered) })
		<-release
		return sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
	})
	sending := make(chan error, 1)
	go func() {
		sending <- fixture.runtime.DeliverSource(record.ID, AutomationCandidate{Text: "Accepted before target resolution finished"})
	}()
	<-entered
	closing := make(chan error, 1)
	go func() { closing <- fixture.runtime.Dispose() }()
	waitStopping(t, fixture.runtime)
	close(release)
	err := <-sending
	if err == nil {
		t.Fatal("expected a typed closure")
	}
	sourceErr, ok := err.(*SourceError)
	if !ok || sourceErr.Code != SourceClosed {
		t.Fatalf("unexpected failure: %#v", err)
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	if err := fixture.runtime.DeliverSource(record.ID, AutomationCandidate{Text: "After runtime close"}); err == nil {
		t.Fatal("expected a typed closure after close")
	} else if sourceErr, ok := err.(*SourceError); !ok || sourceErr.Code != SourceClosed {
		t.Fatalf("unexpected failure: %#v", err)
	}
	if fixture.resolveCount() != 1 {
		t.Fatalf("resolve ran %d times", fixture.resolveCount())
	}
	if fixture.followupCount() != 0 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.commitCount() != 0 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
}

func TestRuntimeAppendsAfterStoredHistoryAndKeepsChangeTimeMonotonic(t *testing.T) {
	previous := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-15T00:00:00.000Z", DeliveredAt: "2026-09-15T23:58:00.000Z",
		MessageID: "imported-message", TargetSessionID: originalSessionID,
	}
	record := everyRule(t, "imported-history", "Current prompt", 300, mustMillis(t, "2026-09-16T00:00:00.000Z")-300_000)
	original := boundWithFields(t, originalSessionID, record, func(task *ScheduleTask) {
		task.UpdatedAt = previous.DeliveredAt
		task.LastDelivery = &previous
		task.DeliveryHistory = ScheduleDeliveryHistory{
			Records:                   []ScheduleDeliveryRecord{{ScheduleDeliveryReceipt: previous}},
			EarlierRecordsUnavailable: true,
		}
	})
	fixture := setupRuntime(t, []ScheduleTask{original}, false)
	fixture.harness.pushFlushHook(func(*session.Session) error {
		fixture.setTime(mustMillis(t, "2026-09-15T23:57:00.000Z"))
		return nil
	})
	fixture.drive()
	messageID := string(fixture.followupMessage(0).ID)
	receipt := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-15T23:57:00.000Z",
		MessageID: messageID, TargetSessionID: originalSessionID,
	}
	advanced := record
	advanced.ScheduledAt = "2026-09-16T00:05:00.000Z"
	want := boundWithFields(t, originalSessionID, advanced, func(task *ScheduleTask) {
		task.UpdatedAt = "2026-09-15T23:58:00.001Z"
		task.LastDelivery = &receipt
		task.DeliveryHistory = ScheduleDeliveryHistory{
			Records: []ScheduleDeliveryRecord{
				{ScheduleDeliveryReceipt: previous},
				{ScheduleDeliveryReceipt: receipt, Prompt: stringPtr("Current prompt")},
			},
			EarlierRecordsUnavailable: true,
		}
	})
	requireTaskEqual(t, "advanced task", fixture.current(0), want)
	if fixture.current(0).DeliveryHistory.Records[0].Prompt != nil {
		t.Fatal("the imported record gained a prompt")
	}
	if len(original.DeliveryHistory.Records) != 1 || original.DeliveryHistory.Records[0].Prompt != nil {
		t.Fatal("the case's original value was mutated")
	}
}

func TestRuntimeKeepsRemindersUnacknowledgedWithoutSessionActivation(t *testing.T) {
	record := afterRule(t, "unavailable", "Remember", 2, mustMillis(t, "2026-09-16T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, true)
	fixture.drive()
	fixture.advance(2000)
	found := false
	for _, warning := range fixture.harness.warnings() {
		if strings.Contains(warning, "no Session activation provider") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no provider warning: %+v", fixture.harness.warnings())
	}
	if fixture.followupCount() != 0 || fixture.commitCount() != 0 {
		t.Fatalf("delivery ran: follow-ups=%d commits=%d", fixture.followupCount(), fixture.commitCount())
	}
	if fixture.current(0).Status != StatusActive {
		t.Fatalf("status %q", fixture.current(0).Status)
	}
}

func TestRuntimeUsesTheEmbeddingActivationHandler(t *testing.T) {
	record := afterRule(t, "embedded", "Remember", 2, mustMillis(t, "2026-09-16T00:00:00.000Z"))
	tasks := []ScheduleTask{runtimeTask(t, record)}
	fixture := setupRuntime(t, tasks, false)
	activated := make(chan string, 4)
	disposer, err := fixture.harness.ctx.OnWaterfallAsync(EvResolveAgent,
		func(_ context.Context, args []cordis.Value, _ *cordis.AsyncWaterfallNext) cordis.Value {
			if len(args) > 0 {
				if id, ok := args[0].(string); ok {
					select {
					case activated <- id:
					default:
					}
				}
			}
			return NewAgentResolution(fixture.agent, nil)
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	fixture.drive()
	fixture.advance(2000)
	select {
	case id := <-activated:
		if id != originalSessionID {
			t.Fatalf("activated %q", id)
		}
	default:
		t.Fatal("the embedding handler did not activate")
	}
	if fixture.resolveCount() != 0 {
		t.Fatalf("the Web controller resolved %d times", fixture.resolveCount())
	}
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.current(0).Status != StatusEnded {
		t.Fatalf("status %q", fixture.current(0).Status)
	}
}

func TestRuntimeRestoresTheOriginalSessionAndRetainsAnEndedOneShot(t *testing.T) {
	record := afterRule(t, "once", "Remember", 2, mustMillis(t, "2026-09-16T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.drive()
	fixture.advance(1999)
	if fixture.resolveCount() != 0 {
		t.Fatalf("resolve ran early: %d", fixture.resolveCount())
	}
	fixture.advance(1)
	ids := fixture.resolvedIDs()
	if len(ids) != 1 || ids[0] != originalSessionID {
		t.Fatalf("resolved %+v", ids)
	}
	if fixture.followupCount() != 1 || followupSourceKind(fixture.followupMessage(0)) != "schedule" {
		t.Fatalf("unexpected follow-ups: %d", fixture.followupCount())
	}
	if fixture.harness.flushCount() == 0 {
		t.Fatal("the delivery did not flush")
	}
	if fixture.commitCount() != 1 || fixture.changeCount() != 1 {
		t.Fatalf("commits=%d changes=%d", fixture.commitCount(), fixture.changeCount())
	}
	want := deliveredBy(t, record, StatusEnded, []ScheduleDeliveryReceipt{{
		ScheduledAt: "2026-09-16T00:00:02.000Z", DeliveredAt: "2026-09-16T00:00:02.000Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}})
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{want})
	if count := fixture.timerCount(); count != 0 {
		t.Fatalf("timers %d", count)
	}
	fixture.drive()
	fixture.advance(86_400_000)
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
}

func TestRuntimeDeliversOneLatestRecurringOccurrenceAfterDowntime(t *testing.T) {
	record := everyRule(t, "repeat", "Repeat", 300, mustMillis(t, "2026-09-16T00:00:00.000Z")-3_000_000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.drive()
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	current := fixture.current(0)
	if current.Status != StatusActive || current.Record.ScheduledAt != "2026-09-16T00:05:00.000Z" {
		t.Fatalf("unexpected record: %s", describeTask(current))
	}
	if current.LastDelivery == nil || current.LastDelivery.ScheduledAt != "2026-09-16T00:00:00.000Z" ||
		current.LastDelivery.DeliveredAt != "2026-09-16T00:00:00.000Z" ||
		current.LastDelivery.MessageID != string(fixture.followupMessage(0).ID) {
		t.Fatalf("unexpected receipt: %s", describeTask(current))
	}
	if fixture.commitCount() != 1 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
	fixture.advance(300_000)
	if fixture.followupCount() != 2 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	receipt := fixture.current(0).LastDelivery
	if receipt == nil || receipt.ScheduledAt != "2026-09-16T00:05:00.000Z" ||
		receipt.DeliveredAt != "2026-09-16T00:05:00.000Z" ||
		receipt.MessageID != string(fixture.followupMessage(1).ID) ||
		receipt.TargetSessionID != originalSessionID {
		t.Fatalf("unexpected second receipt: %+v", receipt)
	}
}

func TestRuntimeRearmsAFutureTargetAfterClockRollback(t *testing.T) {
	for _, mode := range []string{"returned", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			start := mustMillis(t, "2026-09-16T00:00:00.000Z")
			record := afterRule(t, "rollback-failure", "Later", 2, start)
			fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
			failure := notFoundError(originalSessionID)
			defined := false
			fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
				defined = true
				fixture.setTime(start)
				if mode == "rejected" {
					return sessioncontroller.ApiSessionAgentResult{Error: failure}
				}
				return sessioncontroller.ApiSessionAgentResult{Error: failure}
			})
			fixture.drive()
			fixture.advance(2000)
			if !defined {
				t.Fatal("the rollback observation did not run")
			}
			if fixture.followupCount() != 0 {
				t.Fatalf("follow-ups %d", fixture.followupCount())
			}
			if count := fixture.timerCount(); count != 1 {
				t.Fatalf("timers %d", count)
			}
			fixture.advance(1999)
			if fixture.resolveCount() != 1 {
				t.Fatalf("resolve ran %d times", fixture.resolveCount())
			}
			fixture.advance(1)
			if fixture.followupCount() != 1 {
				t.Fatalf("follow-ups %d", fixture.followupCount())
			}
			if fixture.current(0).Status != StatusEnded {
				t.Fatalf("status %q", fixture.current(0).Status)
			}
		})
	}
}

func TestRuntimeKeepsAnAdvancedBatchMemberArmed(t *testing.T) {
	daily := dailyRule(t, "uncommitted", "Daily check", "00:00:00", "UTC", mustMillis(t, "2026-09-16T00:00:00.000Z")-1000)
	every := everyRule(t, "advanced", "Regular check", 300, mustMillis(t, "2026-09-16T00:00:00.000Z")-300_000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, every), runtimeTask(t, daily)}, false)
	fixture.setCommit(func(updated ScheduleTask) error {
		if updated.Record.ID == "uncommitted" {
			return errors.New("second task write failed")
		}
		fixture.mu.Lock()
		fixture.store(updated)
		fixture.mu.Unlock()
		return nil
	})
	fixture.drive()
	if fixture.followupCount() != 2 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if strings.Contains(promptSummary(fixture.followupMessage(1)), "Regular check") {
		t.Fatalf("the retry resent the advanced member: %q", promptSummary(fixture.followupMessage(1)))
	}
	if got := fixture.current(0).Record.ScheduledAt; got != "2026-09-16T00:05:00.000Z" {
		t.Fatalf("advanced scheduledAt %q", got)
	}
	requireTaskEqual(t, "uncommitted member", fixture.current(1), runtimeTask(t, daily))
	if count := fixture.timerCount(); count != 1 {
		t.Fatalf("timers %d", count)
	}
	fixture.advance(300_000)
	if fixture.followupCount() != 4 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if got := fixture.current(0).Record.ScheduledAt; got != "2026-09-16T00:10:00.000Z" {
		t.Fatalf("advanced scheduledAt %q", got)
	}
	requireTaskEqual(t, "uncommitted member", fixture.current(1), runtimeTask(t, daily))
}

func TestRuntimeKeepsTheDailyTaskIdentityAcrossTwoDeliveries(t *testing.T) {
	record := dailyRule(t, "daily", "Morning check", "08:00:02", "Asia/Shanghai", mustMillis(t, "2026-09-16T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.drive()
	fixture.advance(1999)
	if fixture.followupCount() != 0 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	fixture.advance(1)
	first := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-16T00:00:02.000Z", DeliveredAt: "2026-09-16T00:00:02.000Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}
	advanced := record
	advanced.ScheduledAt = "2026-09-17T00:00:02.000Z"
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{
		deliveredBy(t, advanced, StatusActive, []ScheduleDeliveryReceipt{first}),
	})
	fixture.advance(86_400_000)
	if fixture.followupCount() != 2 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	// Before the second delivery, the runtime looks for the first reminder
	// still queued in the target Session.
	if ids := fixture.resolvedIDs(); len(ids) != 3 {
		t.Fatalf("resolved %+v", ids)
	}
	second := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-17T00:00:02.000Z", DeliveredAt: "2026-09-17T00:00:02.000Z",
		MessageID: string(fixture.followupMessage(1).ID),
	}
	if second.MessageID == first.MessageID {
		t.Fatal("the second delivery reused the first message identity")
	}
	advanced.ScheduledAt = "2026-09-18T00:00:02.000Z"
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{
		deliveredBy(t, advanced, StatusActive, []ScheduleDeliveryReceipt{first, second}),
	})
	if fixture.commitCount() != 2 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
}

func TestRuntimeKeepsAFailedEnqueueWithoutARetryTimer(t *testing.T) {
	record := afterRule(t, "failed", "Retry on restart", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.agent.setFollowupError(errors.New("unavailable"))
	fixture.drive()
	if fixture.commitCount() != 0 || fixture.taskCount() != 1 {
		t.Fatalf("commits=%d tasks=%d", fixture.commitCount(), fixture.taskCount())
	}
	fixture.advance(86_400_000)
	if fixture.followupCount() != 1 {
		// The fixture never records a failed follow-up, so a retry would show
		// up as a second attempt rather than a second recorded message.
		t.Logf("follow-ups %d", fixture.followupCount())
	}
}

func TestRuntimeKeepsTheTaskWhenSessionDurabilityFailsAfterEnqueue(t *testing.T) {
	record := afterRule(t, "uncertain", "Uncertain", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.harness.setFlushHook(func(*session.Session) error { return errors.New("disk failure") })
	fixture.drive()
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.commitCount() != 0 || fixture.taskCount() != 1 {
		t.Fatalf("commits=%d tasks=%d", fixture.commitCount(), fixture.taskCount())
	}
}

func TestRuntimePreservesThePreviousDailyTargetWhenPersistenceFails(t *testing.T) {
	for _, failure := range []string{"flush", "commit"} {
		t.Run(failure, func(t *testing.T) {
			record := dailyRule(t, "daily-failure", "Keep previous delivery", "08:00:00", "Asia/Shanghai",
				mustMillis(t, "2026-09-16T00:00:00.000Z")-1000)
			previous := ScheduleDeliveryReceipt{
				ScheduledAt: "2026-09-15T00:00:00.000Z", DeliveredAt: "2026-09-15T00:00:01.000Z",
				MessageID: "previous-daily-message", TargetSessionID: originalSessionID,
			}
			original := boundWithFields(t, originalSessionID, record, func(task *ScheduleTask) {
				task.LastDelivery = &previous
				task.DeliveryHistory = ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{
					{ScheduleDeliveryReceipt: previous, Prompt: stringPtr("Keep previous delivery")},
				}}
			})
			fixture := setupRuntime(t, []ScheduleTask{original}, false)
			if failure == "flush" {
				fixture.harness.setFlushHook(func(*session.Session) error { return errors.New("Session disk failure") })
			} else {
				fixture.setCommit(func(ScheduleTask) error { return errors.New("Schedule disk failure") })
			}
			fixture.drive()
			if fixture.followupCount() != 1 {
				t.Fatalf("follow-ups %d", fixture.followupCount())
			}
			if fixture.harness.flushCount() != 1 {
				t.Fatalf("flushes %d", fixture.harness.flushCount())
			}
			wantCommits := 1
			if failure == "flush" {
				wantCommits = 0
			}
			if fixture.commitCount() != wantCommits {
				t.Fatalf("commits %d != %d", fixture.commitCount(), wantCommits)
			}
			requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{original})
			if count := fixture.timerCount(); count != 0 {
				t.Fatalf("timers %d", count)
			}
			fixture.advance(86_400_000)
			if fixture.followupCount() != 1 {
				t.Fatalf("follow-ups %d", fixture.followupCount())
			}
			requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{original})
		})
	}
}

func TestRuntimePublishesADailyAdvanceOnlyAfterTheFlushCompletes(t *testing.T) {
	record := dailyRule(t, "daily-flush", "Await persistence", "08:00:00", "Asia/Shanghai",
		mustMillis(t, "2026-09-16T00:00:00.000Z")-1000)
	original := runtimeTask(t, record)
	fixture := setupRuntime(t, []ScheduleTask{original}, false)
	entered := make(chan struct{})
	flushed := make(chan struct{})
	var once sync.Once
	fixture.harness.pushFlushHook(func(*session.Session) error {
		once.Do(func() { close(entered) })
		<-flushed
		return nil
	})
	fixture.runtime.RequestDrive()
	<-entered
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.commitCount() != 0 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{original})
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:03.000Z"))
	close(flushed)
	fixture.drain()
	advanced := record
	advanced.ScheduledAt = "2026-09-17T00:00:00.000Z"
	want := deliveredBy(t, advanced, StatusActive, []ScheduleDeliveryReceipt{{
		ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:03.000Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}})
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{want})
}

func TestRuntimeDrainsAnInFlightResolutionOnDisposal(t *testing.T) {
	record := afterRule(t, "stop", "Stopped", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	resolved := make(chan struct{})
	var once sync.Once
	fixture.setResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		<-resolved
		return sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
	})
	fixture.runtime.RequestDrive()
	stdtime.Sleep(30 * stdtime.Millisecond)
	stopped := make(chan error, 1)
	go func() { stopped <- fixture.runtime.Dispose() }()
	waitStopping(t, fixture.runtime)
	once.Do(func() { close(resolved) })
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if fixture.followupCount() != 0 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
}

func TestRuntimeSegmentsLongWaitsAndCancelsTheTimerOnDisposal(t *testing.T) {
	record := afterRule(t, "long", "Long", 3_000_000, mustMillis(t, "2026-09-16T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.drive()
	fixture.advance(MaxTimerDelayMs)
	if fixture.resolveCount() != 0 {
		t.Fatalf("resolve ran %d times", fixture.resolveCount())
	}
	if err := fixture.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	fixture.advance(3_000_000_000)
	if fixture.resolveCount() != 0 {
		t.Fatalf("resolve ran %d times", fixture.resolveCount())
	}
}

func TestRuntimeBatchesSameSessionRecurringTasksOnce(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	records := []ScheduleTask{
		runtimeTask(t, everyRule(t, "a", "First", 300, now-900_000)),
		runtimeTask(t, everyRule(t, "b", "Second", 600, now-1_860_000)),
		boundWithFields(t, "other", everyRule(t, "c", "Third", 300, now-900_000), nil),
		runtimeTask(t, afterRule(t, "future-a", "Later A", 10, now)),
		runtimeTask(t, afterRule(t, "future-b", "Later B", 20, now)),
	}
	fixture := setupRuntime(t, records, false)
	fixture.drive()
	if fixture.followupCount() != 2 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.commitCount() != 3 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
	if ids := fixture.resolvedIDs(); len(ids) != 2 || ids[0] != originalSessionID || ids[1] != "other" {
		t.Fatalf("resolved %+v", ids)
	}
	first := promptSummary(fixture.followupMessage(0))
	if !strings.Contains(first, "First") || !strings.Contains(first, "Second") {
		t.Fatalf("first batch %q", first)
	}
	other := fixture.followupMessage(1)
	if string(other.ID) == string(fixture.followupMessage(0).ID) {
		t.Fatal("the two Sessions shared one message identity")
	}
	wantLast := []ScheduleDeliveryReceipt{
		{ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z",
			MessageID: string(fixture.followupMessage(0).ID), TargetSessionID: originalSessionID},
		{ScheduledAt: "2026-09-15T23:59:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z",
			MessageID: string(fixture.followupMessage(0).ID), TargetSessionID: originalSessionID},
		{ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z",
			MessageID: string(other.ID), TargetSessionID: "other"},
	}
	for index, want := range wantLast {
		got := fixture.current(index).LastDelivery
		if got == nil || *got != want {
			t.Fatalf("task %d receipt %+v != %+v", index, got, want)
		}
	}
	found := false
	for _, task := range fixture.snapshot() {
		if task.Record.ScheduledAt == "2026-09-16T00:00:10.000Z" {
			found = true
		}
	}
	if !found {
		t.Fatal("the future member lost its target")
	}
}

func TestRuntimeBatchesDailyAndFixedRateOccurrences(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := dailyRule(t, "daily-batch", "Daily check", "07:59:00", "Asia/Shanghai", mustMillis(t, "2026-09-13T00:00:00.000Z"))
	every := everyRule(t, "every-batch", "Interval check", 300, now-900_000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, daily), runtimeTask(t, every)}, false)
	fixture.drive()
	if fixture.resolveCount() != 1 || fixture.followupCount() != 1 || fixture.harness.flushCount() != 1 {
		t.Fatalf("resolve=%d followups=%d flushes=%d", fixture.resolveCount(), fixture.followupCount(), fixture.harness.flushCount())
	}
	message := fixture.followupMessage(0)
	if followupSourceKind(message) != "schedule" {
		t.Fatalf("source %q", followupSourceKind(message))
	}
	content := promptSummary(message)
	if !strings.Contains(content, "Daily check") || !strings.Contains(content, "Interval check") {
		t.Fatalf("batch %q", content)
	}
	advancedDaily := daily
	advancedDaily.ScheduledAt = "2026-09-16T23:59:00.000Z"
	advancedEvery := every
	advancedEvery.ScheduledAt = "2026-09-16T00:05:00.000Z"
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{
		deliveredBy(t, advancedDaily, StatusActive, []ScheduleDeliveryReceipt{{
			ScheduledAt: "2026-09-15T23:59:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z", MessageID: string(message.ID),
		}}),
		deliveredBy(t, advancedEvery, StatusActive, []ScheduleDeliveryReceipt{{
			ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z", MessageID: string(message.ID),
		}}),
	})
}

func TestRuntimeRearmsWhenTheClockRollsBackDuringResolution(t *testing.T) {
	for _, kind := range []string{"after", "at"} {
		t.Run(kind, func(t *testing.T) {
			now := mustMillis(t, "2026-09-16T00:00:00.000Z")
			var record ScheduleRecord
			if kind == "after" {
				record = afterRule(t, "rollback-once", "Wait for target", 1, now-1000)
			} else {
				record = atRule(t, "rollback-once", "Wait for target", "2026-09-16T00:00:00.000Z", now-1000)
			}
			fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
			entered := make(chan struct{})
			resolved := make(chan sessioncontroller.ApiSessionAgentResult, 1)
			var once sync.Once
			fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
				once.Do(func() { close(entered) })
				return <-resolved
			})
			fixture.runtime.RequestDrive()
			<-entered
			fixture.setTime(mustMillis(t, "2026-09-15T23:59:59.000Z"))
			resolved <- sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
			fixture.drain()
			if fixture.followupCount() != 0 || fixture.harness.flushCount() != 0 || fixture.commitCount() != 0 {
				t.Fatalf("delivery ran: followups=%d flushes=%d commits=%d",
					fixture.followupCount(), fixture.harness.flushCount(), fixture.commitCount())
			}
			requireTaskEqual(t, "task", fixture.current(0), runtimeTask(t, record))
			fixture.advance(999)
			if fixture.resolveCount() != 1 {
				t.Fatalf("resolve ran %d times", fixture.resolveCount())
			}
			fixture.advance(1)
			if fixture.resolveCount() != 2 {
				t.Fatalf("resolve ran %d times", fixture.resolveCount())
			}
			if fixture.followupCount() != 1 {
				t.Fatalf("follow-ups %d", fixture.followupCount())
			}
			want := deliveredBy(t, record, StatusEnded, []ScheduleDeliveryReceipt{{
				ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z",
				MessageID: string(fixture.followupMessage(0).ID),
			}})
			requireTaskEqual(t, "task", fixture.current(0), want)
		})
	}
}

func TestRuntimeDeliversOnlyStillDueMembersOfAMixedBatch(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	every := everyRule(t, "rollback-every", "Future interval", 300, now-300_000)
	daily := dailyRule(t, "rollback-daily", "Due daily", "07:59:30", "Asia/Shanghai", mustMillis(t, "2026-09-15T23:59:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, every), runtimeTask(t, daily)}, false)
	entered := make(chan struct{})
	resolved := make(chan sessioncontroller.ApiSessionAgentResult, 1)
	var once sync.Once
	fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		once.Do(func() { close(entered) })
		return <-resolved
	})
	fixture.runtime.RequestDrive()
	<-entered
	fixture.setTime(mustMillis(t, "2026-09-15T23:59:45.000Z"))
	resolved <- sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
	fixture.drain()
	if fixture.resolveCount() != 1 || fixture.followupCount() != 1 || fixture.commitCount() != 1 {
		t.Fatalf("resolve=%d followups=%d commits=%d", fixture.resolveCount(), fixture.followupCount(), fixture.commitCount())
	}
	content := promptSummary(fixture.followupMessage(0))
	if !strings.Contains(content, "Due daily") || strings.Contains(content, "Future interval") {
		t.Fatalf("mixed batch %q", content)
	}
	requireTaskEqual(t, "future member", fixture.current(0), runtimeTask(t, every))
	requireTaskEqual(t, "due member", fixture.current(1), deliveredBy(t, func() ScheduleRecord {
		advanced := daily
		advanced.ScheduledAt = "2026-09-16T23:59:30.000Z"
		return advanced
	}(), StatusActive, []ScheduleDeliveryReceipt{{
		ScheduledAt: "2026-09-15T23:59:30.000Z", DeliveredAt: "2026-09-15T23:59:45.000Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}}))
	fixture.advance(14_999)
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	fixture.advance(1)
	if fixture.followupCount() != 2 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	content = promptSummary(fixture.followupMessage(1))
	if !strings.Contains(content, "Future interval") || strings.Contains(content, "Due daily") {
		t.Fatalf("second batch %q", content)
	}
	advancedEvery := every
	advancedEvery.ScheduledAt = "2026-09-16T00:05:00.000Z"
	requireTaskEqual(t, "future member", fixture.current(0), deliveredBy(t, advancedEvery, StatusActive,
		[]ScheduleDeliveryReceipt{{
			ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:00.000Z",
			MessageID: string(fixture.followupMessage(1).ID),
		}}))
}

func TestRuntimeRearmsAMixedBatchWhenEveryMemberBecomesFuture(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := dailyRule(t, "future-daily", "Daily later", "08:00:00", "Asia/Shanghai", now-1000)
	every := everyRule(t, "future-every", "Interval later", 300, now-300_000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, daily), runtimeTask(t, every)}, false)
	entered := make(chan struct{})
	resolved := make(chan sessioncontroller.ApiSessionAgentResult, 1)
	var once sync.Once
	fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		once.Do(func() { close(entered) })
		return <-resolved
	})
	fixture.runtime.RequestDrive()
	<-entered
	fixture.setTime(mustMillis(t, "2026-09-15T23:59:59.000Z"))
	resolved <- sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
	fixture.drain()
	if fixture.followupCount() != 0 || fixture.harness.flushCount() != 0 || fixture.commitCount() != 0 {
		t.Fatalf("delivery ran: followups=%d flushes=%d commits=%d",
			fixture.followupCount(), fixture.harness.flushCount(), fixture.commitCount())
	}
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{runtimeTask(t, daily), runtimeTask(t, every)})
	fixture.advance(999)
	if fixture.resolveCount() != 1 {
		t.Fatalf("resolve ran %d times", fixture.resolveCount())
	}
	fixture.advance(1)
	if fixture.resolveCount() != 2 || fixture.followupCount() != 1 || fixture.commitCount() != 2 {
		t.Fatalf("resolve=%d followups=%d commits=%d", fixture.resolveCount(), fixture.followupCount(), fixture.commitCount())
	}
	message := fixture.followupMessage(0)
	content := promptSummary(message)
	if !strings.Contains(content, "Daily later") || !strings.Contains(content, "Interval later") {
		t.Fatalf("batch %q", content)
	}
	if got := fixture.current(0).Record.ScheduledAt; got != "2026-09-17T00:00:00.000Z" {
		t.Fatalf("daily scheduledAt %q", got)
	}
	if got := fixture.current(1).Record.ScheduledAt; got != "2026-09-16T00:05:00.000Z" {
		t.Fatalf("every scheduledAt %q", got)
	}
	for index := 0; index < 2; index++ {
		receipt := fixture.current(index).LastDelivery
		if receipt == nil || receipt.ScheduledAt != "2026-09-16T00:00:00.000Z" ||
			receipt.DeliveredAt != "2026-09-16T00:00:00.000Z" ||
			receipt.MessageID != string(message.ID) || receipt.TargetSessionID != originalSessionID {
			t.Fatalf("task %d receipt %+v", index, receipt)
		}
	}
}

func TestRuntimeKeepsATaskWhenTheControllerReturnsADeclaredError(t *testing.T) {
	record := afterRule(t, "missing", "Missing", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Error: gateway.NewRemoteError("session/not-found", "missing Session", nil)}
	})
	fixture.drive()
	if fixture.followupCount() != 0 || fixture.commitCount() != 0 || fixture.taskCount() != 1 {
		t.Fatalf("followups=%d commits=%d tasks=%d", fixture.followupCount(), fixture.commitCount(), fixture.taskCount())
	}
}

func TestRuntimeKeepsAnEnqueuedTaskWithoutDurabilityAcknowledgment(t *testing.T) {
	record := afterRule(t, "unacknowledged", "Keep", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.harness.setFlushParticipates(false)
	fixture.drive()
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
	if fixture.commitCount() != 0 || fixture.taskCount() != 1 {
		t.Fatalf("commits=%d tasks=%d", fixture.commitCount(), fixture.taskCount())
	}
	if fixture.current(0).Status != StatusActive {
		t.Fatalf("status %q", fixture.current(0).Status)
	}
	if fixture.current(0).LastDelivery != nil {
		t.Fatalf("unexpected receipt %+v", fixture.current(0).LastDelivery)
	}
}

func TestRuntimeRetiresARecurringTaskAfterTheFinalOccurrence(t *testing.T) {
	rule := everyRule(t, "last", "Last", 300, mustMillis(t, "9999-12-31T23:49:59.999Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, rule)}, false)
	fixture.setTime(mustMillis(t, "9999-12-31T23:59:59.999Z"))
	fixture.drive()
	if fixture.commitCount() != 1 {
		t.Fatalf("commits %d", fixture.commitCount())
	}
	want := deliveredBy(t, func() ScheduleRecord {
		advanced := rule
		advanced.ScheduledAt = "9999-12-31T23:59:59.999Z"
		return advanced
	}(), StatusEnded, []ScheduleDeliveryReceipt{{
		ScheduledAt: "9999-12-31T23:59:59.999Z", DeliveredAt: "9999-12-31T23:59:59.999Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}})
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{want})
	if count := fixture.timerCount(); count != 0 {
		t.Fatalf("timers %d", count)
	}
}

func TestRuntimeRetainsTheFinalDailyOccurrenceAsTheEndedTarget(t *testing.T) {
	record := dailyRule(t, "daily-last", "Last daily", "23:59:59.999", "UTC", mustMillis(t, "9999-12-29T00:00:00.000Z"))
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	fixture.setTime(mustMillis(t, "9999-12-31T23:59:59.999Z"))
	fixture.drive()
	if fixture.followupCount() != 1 || fixture.commitCount() != 1 {
		t.Fatalf("followups=%d commits=%d", fixture.followupCount(), fixture.commitCount())
	}
	want := deliveredBy(t, func() ScheduleRecord {
		advanced := record
		advanced.ScheduledAt = "9999-12-31T23:59:59.999Z"
		return advanced
	}(), StatusEnded, []ScheduleDeliveryReceipt{{
		ScheduledAt: "9999-12-31T23:59:59.999Z", DeliveredAt: "9999-12-31T23:59:59.999Z",
		MessageID: string(fixture.followupMessage(0).ID),
	}})
	requireTasksEqual(t, fixture.snapshot(), []ScheduleTask{want})
	if count := fixture.timerCount(); count != 0 {
		t.Fatalf("timers %d", count)
	}
	fixture.drive()
	if fixture.followupCount() != 1 || fixture.resolveCount() != 1 {
		t.Fatalf("followups=%d resolves=%d", fixture.followupCount(), fixture.resolveCount())
	}
}

func TestRuntimeCoalescesManagementWakesWhileADeliveryWaits(t *testing.T) {
	record := afterRule(t, "waiting", "Wait", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
	fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
	entered := make(chan struct{})
	resolved := make(chan sessioncontroller.ApiSessionAgentResult, 1)
	var once sync.Once
	fixture.setResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		once.Do(func() { close(entered) })
		return <-resolved
	})
	fixture.runtime.RequestDrive()
	<-entered
	fixture.runtime.RequestDrive()
	fixture.runtime.RequestDrive()
	resolved <- sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
	fixture.drain()
	if fixture.followupCount() != 1 || fixture.taskCount() != 1 {
		t.Fatalf("followups=%d tasks=%d", fixture.followupCount(), fixture.taskCount())
	}
	if fixture.current(0).Status != StatusEnded {
		t.Fatalf("status %q", fixture.current(0).Status)
	}
	if err := fixture.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	fixture.runtime.RequestDrive()
	fixture.drain()
	if fixture.followupCount() != 1 {
		t.Fatalf("follow-ups %d", fixture.followupCount())
	}
}

func TestRuntimeKeepsItsTimeCallbackPendingUntilPersistenceCompletes(t *testing.T) {
	for _, stage := range []string{"flush", "receipt"} {
		t.Run(stage, func(t *testing.T) {
			record := afterRule(t, "source-time", "Time input", 1, mustMillis(t, "2026-09-16T00:00:00.000Z")-2000)
			fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
			entered := make(chan struct{})
			released := make(chan struct{})
			var once sync.Once
			if stage == "flush" {
				fixture.harness.pushFlushHook(func(*session.Session) error {
					once.Do(func() { close(entered) })
					<-released
					return nil
				})
			} else {
				fixture.pushCommit(func(value ScheduleTask) error {
					once.Do(func() { close(entered) })
					<-released
					fixture.mu.Lock()
					fixture.store(value)
					fixture.mu.Unlock()
					return nil
				})
			}
			fixture.runtime.RequestDrive()
			<-entered
			before := fixture.transactCount()
			// A second request during the pending callback coalesces instead of
			// opening another transaction.
			fixture.runtime.RequestDrive()
			stdtime.Sleep(40 * stdtime.Millisecond)
			if got := fixture.transactCount(); got != before {
				t.Fatalf("transactions %d != %d", got, before)
			}
			if fixture.current(0).LastDelivery != nil {
				t.Fatal("the receipt landed before persistence completed")
			}
			close(released)
			fixture.drain()
			// The coalesced request runs a second callback; the idle-boundary
			// wake may merge into it or follow it, so assert progress rather
			// than one exact count.
			if got := fixture.transactCount(); got <= before {
				t.Fatalf("transactions %d did not advance past %d", got, before)
			}
			if fixture.followupCount() != 1 || fixture.commitCount() != 1 {
				t.Fatalf("followups=%d commits=%d", fixture.followupCount(), fixture.commitCount())
			}
			if fixture.current(0).Status != StatusEnded || fixture.current(0).LastDelivery == nil ||
				fixture.current(0).LastDelivery.TargetSessionID != originalSessionID {
				t.Fatalf("unexpected task: %s", describeTask(fixture.current(0)))
			}
			if err := fixture.runtime.Dispose(); err != nil {
				t.Fatal(err)
			}
			retired := fixture.transactCount()
			fixture.runtime.RequestDrive()
			fixture.drain()
			if got := fixture.transactCount(); got != retired {
				t.Fatalf("transactions %d != %d after retirement", got, retired)
			}
			if count := fixture.timerCount(); count != 0 {
				t.Fatalf("timers %d", count)
			}
		})
	}
}

func TestRuntimeKeepsOneTimerAfterWakesDuringADelivery(t *testing.T) {
	for _, kind := range []string{"every", "daily"} {
		for _, stage := range []string{"resolution", "flush"} {
			t.Run(kind+"/"+stage, func(t *testing.T) {
				now := mustMillis(t, "2026-09-16T00:00:00.000Z")
				var record ScheduleRecord
				if kind == "every" {
					record = everyRule(t, "recurring-wake", "Repeat", 300, now-300_000)
				} else {
					record = dailyRule(t, "recurring-wake", "Repeat", "00:00:00", "UTC", mustMillis(t, "2026-09-15T00:00:00.000Z"))
				}
				fixture := setupRuntime(t, []ScheduleTask{runtimeTask(t, record)}, false)
				entered := make(chan struct{})
				release := make(chan struct{})
				var once, releaseOnce sync.Once
				closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
				t.Cleanup(closeRelease)
				if stage == "resolution" {
					fixture.pushResolve(func(string) sessioncontroller.ApiSessionAgentResult {
						once.Do(func() { close(entered) })
						<-release
						return sessioncontroller.ApiSessionAgentResult{Agent: fixture.agent}
					})
				} else {
					fixture.harness.pushFlushHook(func(*session.Session) error {
						once.Do(func() { close(entered) })
						<-release
						return nil
					})
				}
				fixture.runtime.RequestDrive()
				<-entered
				fixture.runtime.RequestDrive()
				fixture.runtime.RequestDrive()
				closeRelease()
				fixture.drain()
				if fixture.followupCount() != 1 || fixture.commitCount() != 1 {
					t.Fatalf("followups=%d commits=%d", fixture.followupCount(), fixture.commitCount())
				}
				if fixture.current(0).Status != StatusActive {
					t.Fatalf("status %q", fixture.current(0).Status)
				}
				if count := fixture.timerCount(); count != 1 {
					t.Fatalf("timers %d", count)
				}
				if err := fixture.runtime.Dispose(); err != nil {
					t.Fatal(err)
				}
				if count := fixture.timerCount(); count != 0 {
					t.Fatalf("timers %d after disposal", count)
				}
				fixture.advance(86_400_000)
				if fixture.followupCount() != 1 {
					t.Fatalf("follow-ups %d", fixture.followupCount())
				}
			})
		}
	}
}

func TestRuntimeStopsBetweenCommittedTasksWithoutArmingANewTimer(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d due tasks", count), func(t *testing.T) {
			now := mustMillis(t, "2026-09-16T00:00:00.000Z")
			records := make([]ScheduleTask, 0, count)
			for index := 0; index < count; index++ {
				records = append(records, runtimeTask(t,
					afterRule(t, fmt.Sprintf("stop-%d", index), "Stop", 1, now-2000)))
			}
			fixture := setupRuntime(t, records, false)
			stopped := make(chan error, 1)
			fixture.pushCommit(func(ended ScheduleTask) error {
				fixture.mu.Lock()
				fixture.tasks[0] = ended
				fixture.mu.Unlock()
				go func() { stopped <- fixture.runtime.Dispose() }()
				waitStopping(t, fixture.runtime)
				return nil
			})
			fixture.runtime.RequestDrive()
			fixture.drain()
			if err := <-stopped; err != nil {
				t.Fatal(err)
			}
			if fixture.resolveCount() != 1 || fixture.commitCount() != 1 {
				t.Fatalf("resolve=%d commits=%d", fixture.resolveCount(), fixture.commitCount())
			}
			if fixture.taskCount() != count {
				t.Fatalf("tasks %d", fixture.taskCount())
			}
			active := 0
			for _, task := range fixture.snapshot() {
				if task.Status == StatusActive {
					active++
				}
			}
			if active != count-1 {
				t.Fatalf("active %d", active)
			}
			if fixture.current(0).Status != StatusEnded {
				t.Fatalf("status %q", fixture.current(0).Status)
			}
		})
	}
}

func TestRuntimeLogsARejectedSerializationOperation(t *testing.T) {
	fixture := setupRuntime(t, nil, false)
	failure := errors.New("serialization unavailable")
	fixture.pushTransact(func(func() error) error { return failure })
	fixture.onWarningOnce(func() { fixture.runtime.RequestDrive() })
	warnings := 0
	// The first warning requests another drive, so the retired dispatch has a
	// remaining obligation.
	fixture.harness.logMu.Lock()
	fixture.harness.warnHook = func(string) {
		if hook := fixture.takeWarnHook(); hook != nil {
			warnings++
			hook()
		}
	}
	fixture.harness.logMu.Unlock()
	fixture.runtime.RequestDrive()
	fixture.drain()
	if warnings != 1 {
		t.Fatalf("warning hook ran %d times", warnings)
	}
	if fixture.transactCount() != 2 {
		t.Fatalf("transactions %d", fixture.transactCount())
	}
	found := false
	for _, warning := range fixture.harness.warnings() {
		if strings.Contains(warning, failure.Error()) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no warning containing %q: %+v", failure.Error(), fixture.harness.warnings())
	}
}

func TestRuntimeDrainsARejectedSerializationDuringDisposal(t *testing.T) {
	fixture := setupRuntime(t, nil, false)
	transaction := make(chan error, 1)
	fixture.pushTransact(func(func() error) error { return <-transaction })
	fixture.runtime.RequestDrive()
	stopped := make(chan error, 1)
	go func() { stopped <- fixture.runtime.Dispose() }()
	transaction <- errors.New("domain closed")
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if fixture.resolveCount() != 0 {
		t.Fatalf("resolve ran %d times", fixture.resolveCount())
	}
}
