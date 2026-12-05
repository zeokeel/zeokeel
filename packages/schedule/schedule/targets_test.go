// Port of DSH packages/schedule/schedule/tests/targets.spec.ts.
//
// Host timer and manual delivery of Host tasks to an existing Session, a
// reserved Session, or a fresh Session per occurrence, the minimum interval
// between deliveries of one task, archived target Sessions, and the Workspace
// and title of each Session that a delivery creates.

package schedule

import (
	"context"
	"errors"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
)

// targetsLimits are the runtime limits of the target cases.
var targetsLimits = ScheduleRuntimeLimits{
	Retention: DeliveryRetentionBounds{Days: 30, Records: 200}, NewSessionIntervalMs: 3_600_000,
}

// fakeWorkspace is one Workspace a created Session joins.
type fakeWorkspace struct {
	mu       sync.Mutex
	attached []string
}

// AttachSession implements WorkspaceAttacher.
func (w *fakeWorkspace) AttachSession(id session.SessionID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.attached = append(w.attached, string(id))
	return nil
}

// attachmentCount reports how many Sessions joined.
func (w *fakeWorkspace) attachmentCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.attached)
}

// registry is the Workspace registry fixture of one case.
type registryFixture struct {
	mu       sync.Mutex
	archived []string
	resolve  func(path string) (WorkspaceAttacher, error)
	lookups  []string
}

// ArchivedSessionIDs implements WorkspaceGateway.
func (r *registryFixture) ArchivedSessionIDs() []session.SessionID {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]session.SessionID, 0, len(r.archived))
	for _, id := range r.archived {
		ids = append(ids, session.SessionID(id))
	}
	return ids
}

// ResolveByPath implements WorkspaceGateway.
func (r *registryFixture) ResolveByPath(path string) (WorkspaceAttacher, error) {
	r.mu.Lock()
	r.lookups = append(r.lookups, path)
	hook := r.resolve
	r.mu.Unlock()
	if hook == nil {
		return nil, nil
	}
	return hook(path)
}

// setArchived replaces the archive set.
func (r *registryFixture) setArchived(ids ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.archived = append([]string{}, ids...)
}

// clearArchive empties the archive set.
func (r *registryFixture) clearArchive() {
	r.setArchived()
}

// resolveCalls lists the resolved directories.
func (r *registryFixture) resolveCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.lookups...)
}

// titleFixture is the Session-title observation of one case.
type titleFixture struct {
	mu     sync.Mutex
	titles map[*session.Session]string
}

// Get implements TitleGateway.
func (f *titleFixture) Get(target *session.Session) *sessiontitle.SessionTitleSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	title, ok := f.titles[target]
	if !ok {
		return nil
	}
	return &sessiontitle.SessionTitleSnapshot{Title: title}
}

// Rename implements TitleGateway.
func (f *titleFixture) Rename(target *session.Session, title string) (*sessiontitle.SessionTitleSnapshot, error) {
	if strings.TrimFunc(title, func(r rune) bool { return r == '\u200b' || r == ' ' }) == "" {
		return nil, &sessiontitle.SessionTitleInvalidError{Message: "session title must contain visible characters"}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.titles == nil {
		f.titles = map[*session.Session]string{}
	}
	f.titles[target] = title
	return &sessiontitle.SessionTitleSnapshot{Title: title}, nil
}

// titleOf reads one Session's title.
func (f *titleFixture) titleOf(target *session.Session) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.titles[target]
}

// targetsFixture is one runtime over the fixture harness.
type targetsFixture struct {
	t         *testing.T
	harness   *scheduleHarness
	runtime   *ScheduleRuntime
	tasks     []ScheduleTask
	agents    map[string]*HarnessAgent
	commits   int
	commit    func(ScheduleTask) error
	commitMu  sync.Mutex
	workspace *registryFixture
	titles    *titleFixture
}

// setupTargets builds DSH's `setup(tasks, limits)`: the harness resolves and
// creates Sessions through recorded fixtures, and the runtime commits into the
// case's own task slice.
func setupTargets(t *testing.T, tasks []ScheduleTask, limits ScheduleRuntimeLimits, options *ActivateOptions) *targetsFixture {
	t.Helper()
	var harness *scheduleHarness
	if options == nil {
		harness = boot(t, t.TempDir(), nil)
	} else {
		booted, err := tryBoot(t, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		harness = booted
	}
	fixture := &targetsFixture{
		t: t, harness: harness, tasks: tasks, agents: map[string]*HarnessAgent{},
		workspace: &registryFixture{}, titles: &titleFixture{},
	}
	harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		fixture.commitMu.Lock()
		fixtureAgent, ok := fixture.agents[id]
		fixture.commitMu.Unlock()
		if !ok {
			return sessioncontroller.ApiSessionAgentResult{Error: notFoundError(id)}
		}
		return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
	})
	harness.controller.setCreate(func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		if request.SessionID == "" {
			return sessioncontroller.SessionCreateValue{}, errors.New("expected reserved Session id")
		}
		fixtureAgent := agentFor(t, harness.ctx, string(request.SessionID), nil)
		fixture.commitMu.Lock()
		fixture.agents[string(request.SessionID)] = fixtureAgent
		fixture.commitMu.Unlock()
		return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
	})
	runtime := NewScheduleRuntime(harness.ctx, harness.clock,
		func() []ScheduleTask { return fixture.snapshot() },
		func(work func() error) error { return work() },
		func(next ScheduleTask) error {
			fixture.commitMu.Lock()
			defer fixture.commitMu.Unlock()
			fixture.commits++
			for index, item := range fixture.tasks {
				if item.Record.ID == next.Record.ID {
					fixture.tasks[index] = next
					return nil
				}
			}
			fixture.tasks = append(fixture.tasks, next)
			return nil
		}, func() {}, limits,
		func(id string) (coreagent.Agent, error) {
			result := harness.controller.ResolveAgent(session.SessionID(id))
			if result.Error != nil {
				return nil, result.Error
			}
			return result.Agent, nil
		},
		func() (sessionController, error) { return harness.controller, nil })
	fixture.commit = func(next ScheduleTask) error {
		fixture.commitMu.Lock()
		defer fixture.commitMu.Unlock()
		fixture.commits++
		for index, item := range fixture.tasks {
			if item.Record.ID == next.Record.ID {
				fixture.tasks[index] = next
				return nil
			}
		}
		fixture.tasks = append(fixture.tasks, next)
		return nil
	}
	runtime.SetWorkspaces(fixture.workspace)
	runtime.SetTitles(fixture.titles)
	fixture.runtime = runtime
	t.Cleanup(func() { _ = runtime.Dispose() })
	return fixture
}

// snapshot copies the current task slice.
func (f *targetsFixture) snapshot() []ScheduleTask {
	f.commitMu.Lock()
	defer f.commitMu.Unlock()
	return append([]ScheduleTask{}, f.tasks...)
}

// current reads the case's task at index.
func (f *targetsFixture) current(index int) ScheduleTask {
	f.commitMu.Lock()
	defer f.commitMu.Unlock()
	return f.tasks[index]
}

// commitCount reports how many commits ran.
func (f *targetsFixture) commitCount() int {
	f.commitMu.Lock()
	defer f.commitMu.Unlock()
	return f.commits
}

// putAgent registers one resolvable Agent for a Session identity.
func (f *targetsFixture) putAgent(id string, fixtureAgent *HarnessAgent) {
	f.commitMu.Lock()
	defer f.commitMu.Unlock()
	f.agents[id] = fixtureAgent
}

// agentOf reads one session's fixture Agent.
func (f *targetsFixture) agentOf(id string) *HarnessAgent {
	f.commitMu.Lock()
	defer f.commitMu.Unlock()
	return f.agents[id]
}

// through recorded fixtures and commits into the case's own task slice.
func bootWithTasks(t *testing.T, tasks []ScheduleTask, limits ScheduleRuntimeLimits, noController bool) *targetsFixture {
	t.Helper()
	var harness *scheduleHarness
	if noController {
		harness = bootWithoutController(t, t.TempDir(), nil, nil)
	} else {
		harness = boot(t, t.TempDir(), nil)
	}
	fixture := &targetsFixture{
		t: t, harness: harness, tasks: tasks, agents: map[string]*HarnessAgent{},
		workspace: &registryFixture{}, titles: &titleFixture{},
	}
	harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		fixture.commitMu.Lock()
		fixtureAgent, ok := fixture.agents[id]
		fixture.commitMu.Unlock()
		if !ok {
			return sessioncontroller.ApiSessionAgentResult{Error: notFoundError(id)}
		}
		return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
	})
	harness.controller.setCreate(func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		if request.SessionID == "" {
			return sessioncontroller.SessionCreateValue{}, errors.New("expected reserved Session id")
		}
		fixtureAgent := agentFor(t, harness.ctx, string(request.SessionID), nil)
		fixture.commitMu.Lock()
		fixture.agents[string(request.SessionID)] = fixtureAgent
		fixture.commitMu.Unlock()
		return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
	})
	runtime := NewScheduleRuntime(harness.ctx, harness.clock,
		func() []ScheduleTask { return fixture.snapshot() },
		func(work func() error) error { return work() },
		func(next ScheduleTask) error {
			fixture.commitMu.Lock()
			defer fixture.commitMu.Unlock()
			fixture.commits++
			for index, item := range fixture.tasks {
				if item.Record.ID == next.Record.ID {
					fixture.tasks[index] = next
					return nil
				}
			}
			fixture.tasks = append(fixture.tasks, next)
			return nil
		}, func() {}, limits,
		func(id string) (coreagent.Agent, error) {
			result := harness.controller.ResolveAgent(session.SessionID(id))
			if result.Error != nil {
				return nil, result.Error
			}
			return result.Agent, nil
		},
		func() (sessionController, error) {
			if noController {
				return nil, errNoSessionController
			}
			return harness.controller, nil
		})
	fixture.commit = func(next ScheduleTask) error {
		fixture.commitMu.Lock()
		defer fixture.commitMu.Unlock()
		fixture.commits++
		for index, item := range fixture.tasks {
			if item.Record.ID == next.Record.ID {
				fixture.tasks[index] = next
				return nil
			}
		}
		fixture.tasks = append(fixture.tasks, next)
		return nil
	}
	runtime.SetWorkspaces(fixture.workspace)
	runtime.SetTitles(fixture.titles)
	fixture.runtime = runtime
	t.Cleanup(func() { _ = runtime.Dispose() })
	return fixture
}

// drive requests a time input and waits for condition.
func (f *targetsFixture) drive(condition func() bool) {
	f.t.Helper()
	f.runtime.RequestDrive()
	deadline := stdtime.Now().Add(2 * stdtime.Second)
	for stdtime.Now().Before(deadline) {
		if condition() {
			// Wait for the settled drive: the delivery commit and the slot
			// release run after the first observable effect.
			stable := true
			for attempt := 0; attempt < 5; attempt++ {
				stdtime.Sleep(10 * stdtime.Millisecond)
				if !condition() {
					stable = false
					break
				}
			}
			if stable {
				return
			}
			continue
		}
		stdtime.Sleep(stdtime.Millisecond)
	}
	f.t.Fatalf("condition did not hold; warnings=%+v", f.harness.warnings())
}

// settle lets an in-flight drive finish before a negative assertion.
func (f *targetsFixture) settle() {
	f.t.Helper()
	stdtime.Sleep(30 * stdtime.Millisecond)
}

// setTime moves the fake clock.
func (f *targetsFixture) setTime(millis int64) { f.harness.clock.Set(millis) }

// followupCountOf reports the follow-ups of one recorded Agent.
func (f *targetsFixture) followupCountOf(id string) int {
	if fixtureAgent := f.agentOf(id); fixtureAgent != nil {
		return fixtureAgent.followupCount()
	}
	return 0
}

// keepCreatedSessionsBusy keeps each Session that a delivery creates busy: its
// Agent stays running and never reaches whole-agent idle (DSH
// `keepCreatedSessionsBusy`).
func (f *targetsFixture) keepCreatedSessionsBusy() {
	create := f.harness.controller.createHook()
	f.harness.controller.setCreate(func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		created, err := create(request)
		if err != nil {
			return created, err
		}
		fixtureAgent := f.agentOf(string(created.SessionID))
		fixtureAgent.setStatus(coreagent.StatusRunning)
		fixtureAgent.setWhenIdle(func(context.Context) error {
			select {}
		})
		return created, nil
	})
}

// targetTask builds DSH's `task(target, rrule, fields)` value.
func targetTask(t *testing.T, harness *scheduleHarness, target ScheduleTarget, rrule string, fields func(*ScheduleTask)) ScheduleTask {
	t.Helper()
	if rrule == "" {
		rrule = "DTSTART:20260916T000001Z\nRRULE:FREQ=DAILY;COUNT=1"
	}
	record, err := CreateRRuleScheduleRecord("task", "Task", "Do work", rrule, harness.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	return taskValue(t, record, target, fields)
}

// receiptOf builds one stored receipt.
func receiptOf(scheduledAt, deliveredAt, messageID, targetSessionID string) *ScheduleDeliveryReceipt {
	return &ScheduleDeliveryReceipt{
		ScheduledAt: scheduledAt, DeliveredAt: deliveredAt,
		MessageID: messageID, TargetSessionID: targetSessionID,
	}
}

// withHistory attaches one receipt and its history record to a task.
func withHistory(receipt *ScheduleDeliveryReceipt, prompt string) func(*ScheduleTask) {
	return func(task *ScheduleTask) {
		task.LastDelivery = receipt
		task.DeliveryHistory = ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{{ScheduleDeliveryReceipt: *receipt, Prompt: stringPtr(prompt)}}}
	}
}

// nthIDTask builds one task of the two-task grouping cases.
func nthIDTask(t *testing.T, harness *scheduleHarness, id, sessionID, rrule string) ScheduleTask {
	t.Helper()
	record, err := CreateRRuleScheduleRecord(id, id, "Do work", rrule, harness.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	return taskValue(t, record, ScheduleTarget{Kind: TargetSession, SessionID: sessionID}, nil)
}

func TestTargetsDeliverToADesignatedSessionAndRetainAnEndedReceipt(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))

	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	current := fixture.current(0)
	if current.Status != StatusEnded {
		t.Fatalf("unexpected status %q", current.Status)
	}
	if len(current.InvolvedSessionIDs) != 1 || current.InvolvedSessionIDs[0] != "target" {
		t.Fatalf("unexpected involved sessions: %+v", current.InvolvedSessionIDs)
	}
	if current.LastDelivery == nil || current.LastDelivery.TargetSessionID != "target" ||
		current.LastDelivery.ScheduledAt != "2026-09-16T00:00:01.000Z" {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
}

func TestTargetsCreateANewOnceSessionWhenTheReservedIdentityIsAbsent(t *testing.T) {
	for _, source := range []string{"Web", "persistence"} {
		t.Run(source, func(t *testing.T) {
			harness := boot(t, t.TempDir(), nil)
			tasks := []ScheduleTask{targetTask(t, harness,
				ScheduleTarget{Kind: TargetNewOnce, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work")}}, "", nil)}
			fixture := bootWithTasks(t, tasks, targetsLimits, false)
			absent := notFoundError("reserved")
			first := true
			fixture.harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
				fixture.commitMu.Lock()
				fixtureAgent, ok := fixture.agents[id]
				fixture.commitMu.Unlock()
				if first {
					first = false
					return sessioncontroller.ApiSessionAgentResult{Error: absent}
				}
				if !ok {
					return sessioncontroller.ApiSessionAgentResult{Error: absent}
				}
				return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
			})
			fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
			fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
			calls := fixture.harness.controller.created()
			if len(calls) != 1 || string(calls[0].SessionID) != "reserved" ||
				calls[0].Cwd == nil || *calls[0].Cwd != "/work" {
				t.Fatalf("unexpected creations: %+v", calls)
			}
			current := fixture.current(0)
			if current.Target.Kind != TargetSession || current.Target.SessionID != "reserved" ||
				len(current.InvolvedSessionIDs) != 1 || current.InvolvedSessionIDs[0] != "reserved" {
				t.Fatalf("unexpected target: %+v", current)
			}
		})
	}
}

func TestTargetsKeepAStoredTaskAndReportFailureWithoutSessionCreation(t *testing.T) {
	for _, kind := range []string{TargetNewOnce, TargetNew} {
		t.Run(kind, func(t *testing.T) {
			harness := boot(t, t.TempDir(), nil)
			target := ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}}
			if kind == TargetNewOnce {
				target = ScheduleTarget{Kind: kind, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{}}
			}
			tasks := []ScheduleTask{targetTask(t, harness, target, "", nil)}
			original := tasks[0]
			fixture := bootWithTasks(t, tasks, targetsLimits, true)

			fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
			fixture.drive(func() bool {
				return strings.Contains(strings.Join(fixture.harness.warnings(), "\n"), "were not acknowledged")
			})
			warnings := fixture.harness.warnings()
			if !strings.Contains(warnings[len(warnings)-1], "no Session creation provider") {
				t.Fatalf("unexpected warnings: %+v", warnings)
			}
			if fixture.harness.controller.createCount() != 0 || len(fixture.agents) != 0 {
				t.Fatal("a Host without a provider creates nothing")
			}
			current := fixture.current(0)
			if current.Status != StatusActive || current.LastDelivery != nil {
				t.Fatalf("unexpected task: %+v", current)
			}
			if kind == TargetNew {
				if current.PendingDelivery == nil || current.PendingDelivery.TargetSessionID == "" {
					t.Fatalf("the reserved identity persists: %+v", current.PendingDelivery)
				}
				if fixture.commitCount() != 1 {
					t.Fatalf("unexpected commit count %d", fixture.commitCount())
				}
			} else if fixture.commitCount() != 0 {
				t.Fatalf("unexpected commit count %d", fixture.commitCount())
			}
			_ = original
		})
	}
}

func TestTargetsPersistAPendingIdentityBeforeCreatingANewSession(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	reserved := ""
	for _, call := range fixture.harness.controller.created() {
		reserved = string(call.SessionID)
	}
	if reserved == "" {
		t.Fatal("no creation ran")
	}
	if fixture.harness.controller.createCount() != 1 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
	current := fixture.current(0)
	if current.PendingDelivery != nil {
		t.Fatalf("the reservation survives: %+v", current.PendingDelivery)
	}
	if current.LastDelivery == nil || current.LastDelivery.TargetSessionID != reserved {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
	// A Session created for one occurrence is not told about later changes.
	if len(current.InvolvedSessionIDs) != 0 {
		t.Fatalf("unexpected involved sessions: %+v", current.InvolvedSessionIDs)
	}
}

func TestTargetsRunPerOccurrenceTasksImmediatelyInFreshSessions(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	initial := fixture.current(0)

	first, err := fixture.runtime.RunNow(initial.Record.ID)
	if err != nil || !first.Admitted {
		t.Fatalf("unexpected first run: %+v %v", first, err)
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:59:59.000Z"))
	second, err := fixture.runtime.RunNow(initial.Record.ID)
	if err != nil || second.Admitted {
		t.Fatalf("unexpected second run: %+v %v", second, err)
	}
	if end, ok := fixture.runtime.DeliveryFloorEnd(fixture.current(0)); !ok || end != mustMillis(t, "2026-09-16T01:00:00.000Z") {
		t.Fatalf("unexpected floor end %d %v", end, ok)
	}
	fixture.setTime(mustMillis(t, "2026-09-16T01:00:00.000Z"))
	third, err := fixture.runtime.RunNow(initial.Record.ID)
	if err != nil || !third.Admitted {
		t.Fatalf("unexpected third run: %+v %v", third, err)
	}
	current := fixture.current(0)
	if current.Status != StatusActive || current.Record.ScheduledAt != initial.Record.ScheduledAt ||
		len(current.InvolvedSessionIDs) != 0 {
		t.Fatalf("unexpected task: %+v", current)
	}
	targets := map[string]bool{}
	for _, record := range current.DeliveryHistory.Records {
		targets[record.TargetSessionID] = true
	}
	if len(current.DeliveryHistory.Records) != 2 || len(targets) != 2 {
		t.Fatalf("unexpected history: %+v", current.DeliveryHistory.Records)
	}
}

func TestTargetsDeliverTheLatestMissedOccurrenceOnce(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY;COUNT=5", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	fixture.setTime(mustMillis(t, "2026-09-16T00:02:30.000Z"))

	fixture.drive(func() bool { return agent.followupCount() == 1 })
	current := fixture.current(0)
	if current.Status != StatusActive || current.Record.ScheduledAt != "2026-09-16T00:03:01.000Z" ||
		current.LastDelivery == nil || current.LastDelivery.ScheduledAt != "2026-09-16T00:02:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
	fixture.settle()
	if agent.followupCount() != 1 {
		t.Fatalf("the late delivery holds no interval: %d", agent.followupCount())
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:03:01.000Z"))
	fixture.drive(func() bool { return agent.followupCount() == 2 })
	if got := fixture.current(0).LastDelivery.ScheduledAt; got != "2026-09-16T00:03:01.000Z" {
		t.Fatalf("unexpected occurrence %q", got)
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:04:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	current = fixture.current(0)
	if current.Status != StatusEnded || current.LastDelivery.ScheduledAt != "2026-09-16T00:04:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
}

func TestTargetsKeepMinutelyOccurrencesOnTimeWhenEachFlushTakesTime(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY;COUNT=4", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	var enqueuedMu sync.Mutex
	enqueuedAt := []string{}
	countEnqueued := func() int {
		enqueuedMu.Lock()
		defer enqueuedMu.Unlock()
		return len(enqueuedAt)
	}
	fixture.harness.setFlushHook(func(*session.Session) error {
		enqueuedMu.Lock()
		enqueuedAt = append(enqueuedAt, canonicalInstant(fixture.harness.clock.Now()))
		enqueuedMu.Unlock()
		fixture.harness.clock.Set(fixture.harness.clock.Now() + 20)
		return nil
	})
	for index, at := range []string{"2026-09-16T00:00:01.000Z", "2026-09-16T00:01:01.000Z", "2026-09-16T00:02:01.000Z", "2026-09-16T00:03:01.000Z"} {
		fixture.setTime(mustMillis(t, at))
		want := index + 1
		fixture.drive(func() bool { return countEnqueued() == want })
	}
	enqueuedMu.Lock()
	got := strings.Join(enqueuedAt, ",")
	enqueuedMu.Unlock()
	expected := []string{"2026-09-16T00:00:01.000Z", "2026-09-16T00:01:01.000Z", "2026-09-16T00:02:01.000Z", "2026-09-16T00:03:01.000Z"}
	if got != strings.Join(expected, ",") {
		t.Fatalf("unexpected enqueue times: %+v", enqueuedAt)
	}
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if got := fixture.current(0).LastDelivery.DeliveredAt; got != "2026-09-16T00:03:01.020Z" {
		t.Fatalf("unexpected deliveredAt %q", got)
	}
}

func TestTargetsHoldOnlyTheOccurrenceInsideAManualRunInterval(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"},
		"DTSTART:20260916T000101Z\nRRULE:FREQ=MINUTELY;COUNT=3", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	var enqueuedMu sync.Mutex
	enqueuedAt := []string{}
	countEnqueued := func() int {
		enqueuedMu.Lock()
		defer enqueuedMu.Unlock()
		return len(enqueuedAt)
	}
	fixture.harness.setFlushHook(func(*session.Session) error {
		enqueuedMu.Lock()
		enqueuedAt = append(enqueuedAt, canonicalInstant(fixture.harness.clock.Now()))
		enqueuedMu.Unlock()
		return nil
	})
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:31.000Z"))
	if result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID); err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}
	// 00:01:01 waits until 60 seconds after the run; 00:02:01 and 00:03:01
	// keep their times.
	for index, target := range []string{"2026-09-16T00:01:31.000Z", "2026-09-16T00:02:01.000Z", "2026-09-16T00:03:01.000Z"} {
		fixture.setTime(mustMillis(t, target))
		want := index + 2
		fixture.drive(func() bool { return countEnqueued() == want })
	}
	enqueuedMu.Lock()
	got := strings.Join(enqueuedAt, ",")
	enqueuedMu.Unlock()
	expected := []string{"2026-09-16T00:00:31.000Z", "2026-09-16T00:01:31.000Z", "2026-09-16T00:02:01.000Z", "2026-09-16T00:03:01.000Z"}
	if got != strings.Join(expected, ",") {
		t.Fatalf("unexpected enqueue times: %+v", enqueuedAt)
	}
	current := fixture.current(0)
	if current.Status != StatusEnded || current.LastDelivery.ScheduledAt != "2026-09-16T00:03:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
}

func TestTargetsDeliverTwoTasksOfOneSessionTogetherAgainAfterAManualRunHeldOne(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	rrule := "DTSTART:20260916T000101Z\nRRULE:FREQ=MINUTELY;COUNT=2"
	tasks := []ScheduleTask{
		nthIDTask(t, harness, "first", "target", rrule),
		nthIDTask(t, harness, "second", "target", rrule),
	}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:46.000Z"))
	if result, err := fixture.runtime.RunNow("first"); err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}

	fixture.setTime(mustMillis(t, "2026-09-16T00:01:01.000Z"))
	fixture.drive(func() bool { return agent.followupCount() == 2 })
	fixture.setTime(mustMillis(t, "2026-09-16T00:01:46.000Z"))
	fixture.drive(func() bool { return agent.followupCount() == 3 })
	fixture.setTime(mustMillis(t, "2026-09-16T00:02:01.000Z"))
	fixture.drive(func() bool {
		return fixture.current(0).LastDelivery != nil && fixture.current(1).LastDelivery != nil &&
			fixture.current(1).LastDelivery.ScheduledAt == "2026-09-16T00:02:01.000Z"
	})

	first := fixture.current(0)
	second := fixture.current(1)
	if first.LastDelivery == nil || second.LastDelivery == nil {
		t.Fatalf("missing receipts: %+v %+v", first.LastDelivery, second.LastDelivery)
	}
	if first.LastDelivery.ScheduledAt != "2026-09-16T00:02:01.000Z" ||
		second.LastDelivery.ScheduledAt != "2026-09-16T00:02:01.000Z" {
		t.Fatalf("unexpected occurrences: %+v %+v", first.LastDelivery, second.LastDelivery)
	}
	if first.LastDelivery.MessageID != second.LastDelivery.MessageID {
		t.Fatal("the grouped delivery uses one message")
	}
}

func TestTargetsLimitAFrequentNewSessionTaskToTheConfiguredInterval(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY", nil)}
	limits := ScheduleRuntimeLimits{Retention: targetsLimits.Retention, NewSessionIntervalMs: 7_200_000}
	fixture := bootWithTasks(t, tasks, limits, false)

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 1 })
	fixture.setTime(mustMillis(t, "2026-09-16T01:59:00.000Z"))
	fixture.runtime.RequestDrive()
	fixture.settle()
	if fixture.harness.controller.createCount() != 1 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
	fixture.setTime(mustMillis(t, "2026-09-16T02:00:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 2 })
	current := fixture.current(0)
	if current.Status != StatusActive || current.LastDelivery == nil ||
		current.LastDelivery.ScheduledAt != "2026-09-16T02:00:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
}

func TestTargetsLaunchEachOccurrenceWhileEarlierLaunchesStillRun(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY;COUNT=3", nil)}
	limits := ScheduleRuntimeLimits{Retention: targetsLimits.Retention, NewSessionIntervalMs: 60_000}
	fixture := bootWithTasks(t, tasks, limits, false)
	fixture.keepCreatedSessionsBusy()

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 1 })
	fixture.setTime(mustMillis(t, "2026-09-16T00:01:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 2 })
	fixture.setTime(mustMillis(t, "2026-09-16T00:02:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 3 })

	current := fixture.current(0)
	targets := map[string]bool{}
	for _, record := range current.DeliveryHistory.Records {
		targets[record.TargetSessionID] = true
	}
	if len(targets) != 3 {
		t.Fatalf("unexpected targets: %+v", current.DeliveryHistory.Records)
	}
	if fixture.runtime.IsExecutionActive(current.Record.ID) {
		t.Fatal("a per-occurrence target holds no slot")
	}
	if current.Status != StatusEnded || current.LastDelivery.ScheduledAt != "2026-09-16T00:02:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
}

func TestTargetsAdmitAManualRunWhileAnEarlierLaunchStillRuns(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", nil)}
	limits := ScheduleRuntimeLimits{Retention: targetsLimits.Retention, NewSessionIntervalMs: 60_000}
	fixture := bootWithTasks(t, tasks, limits, false)
	fixture.keepCreatedSessionsBusy()
	id := fixture.current(0).Record.ID

	if result, err := fixture.runtime.RunNow(id); err != nil || !result.Admitted {
		t.Fatalf("unexpected first run: %+v %v", result, err)
	}
	if fixture.runtime.IsExecutionActive(id) {
		t.Fatal("a per-occurrence target holds no slot")
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:01:00.000Z"))
	if result, err := fixture.runtime.RunNow(id); err != nil || !result.Admitted {
		t.Fatalf("unexpected second run: %+v %v", result, err)
	}
	if fixture.harness.controller.createCount() != 2 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
}

func TestTargetsWakeTheIdleEarlierSessionAndStillLaunchTheDueOccurrence(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	earlier := llmCreateUserMessage("Do work")
	receipt := receiptOf("2026-09-15T23:59:01.000Z", "2026-09-15T23:59:01.000Z", earlierID(earlier), "previous")
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY", withHistory(receipt, "Do work"))}
	limits := ScheduleRuntimeLimits{Retention: targetsLimits.Retention, NewSessionIntervalMs: 60_000}
	fixture := bootWithTasks(t, tasks, limits, false)
	waiting := agentFor(t, fixture.harness.ctx, "previous", nil)
	waiting.setInbox(&stubInbox{nextTurn: []llm.Message{earlier}})
	fixture.putAgent("previous", waiting)

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.harness.controller.createCount() == 1 })
	if waiting.followupCount() != 1 || waiting.followupMessages()[0].ID != earlier.ID {
		t.Fatalf("the queued reminder was not requeued: %+v", waiting.followupMessages())
	}
	if pending := waiting.Inbox().NextTurn(); len(pending) != 0 {
		t.Fatalf("the removed reminder survives: %+v", pending)
	}
	current := fixture.current(0)
	if current.LastDelivery == nil || current.LastDelivery.TargetSessionID == "previous" {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
	if fixture.runtime.IsExecutionActive(current.Record.ID) {
		t.Fatal("a per-occurrence target holds no slot")
	}
}

func TestTargetsFallThroughFromAnUnavailableRestartReceipt(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	receipt := receiptOf("2026-09-15T23:59:00.000Z", "2026-09-15T23:59:00.000Z", "unavailable-receipt", "target")
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"}, "",
		withHistory(receipt, "Do work"))}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	failNext := true
	fixture.harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		if failNext {
			failNext = false
			return sessioncontroller.ApiSessionAgentResult{}
		}
		if fixtureAgent := fixture.agentOf(id); fixtureAgent != nil {
			return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
		}
		return sessioncontroller.ApiSessionAgentResult{Error: notFoundError(id)}
	})

	result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID)
	if err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}
	if agent.followupCount() != 1 {
		t.Fatalf("unexpected follow-ups %d", agent.followupCount())
	}
}

func TestTargetsRefuseAManualExecutionThatResolvesAfterShutdown(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"},
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	gate := make(chan struct{})
	fixture.harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		<-gate
		return sessioncontroller.ApiSessionAgentResult{Agent: agent}
	})
	type outcome struct {
		result *runResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID)
		done <- outcome{result: result, err: err}
	}()
	waitFor(t, func() bool { return fixture.harness.controller.resolveCount() == 1 })
	if err := fixture.runtime.Dispose(); err != nil {
		t.Fatal(err)
	}
	close(gate)
	final := <-done
	if final.err == nil || !strings.Contains(final.err.Error(), "Schedule runtime is stopping") {
		t.Fatalf("unexpected failure %v", final.err)
	}
	if agent.followupCount() != 0 || fixture.commitCount() != 0 {
		t.Fatal("a refused run delivers nothing")
	}
}

func TestTargetsRefuseAManualExecutionOfAnArchivedTarget(t *testing.T) {
	for _, kind := range []string{TargetSession, TargetNewOnce, TargetNew} {
		t.Run(kind, func(t *testing.T) {
			harness := boot(t, t.TempDir(), nil)
			target := ScheduleTarget{Kind: TargetSession, SessionID: "target"}
			switch kind {
			case TargetNew:
				target = ScheduleTarget{Kind: kind, Create: &ScheduleSessionCreateSpec{}}
			case TargetNewOnce:
				target = ScheduleTarget{Kind: kind, SessionID: "target", Create: &ScheduleSessionCreateSpec{}}
			}
			fields := func(task *ScheduleTask) { task.Status = StatusPaused }
			if kind == TargetNew {
				fields = func(task *ScheduleTask) {
					task.Status = StatusPaused
					task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "target"}
				}
			}
			tasks := []ScheduleTask{targetTask(t, harness, target, "DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", fields)}
			fixture := bootWithTasks(t, tasks, targetsLimits, false)
			agent := agentFor(t, fixture.harness.ctx, "target", nil)
			fixture.putAgent("target", agent)
			fixture.workspace.setArchived("target")

			_, err := fixture.runtime.RunNow(fixture.current(0).Record.ID)
			remote, ok := err.(*gateway.RemoteError)
			if !ok || remote.Code != "schedule/target-archived" {
				t.Fatalf("unexpected failure %v", err)
			}
			if details, ok := remote.Details["sessionId"]; !ok || details != "target" {
				t.Fatalf("unexpected details: %+v", remote.Details)
			}
			if fixture.harness.controller.resolveCount() != 0 || fixture.harness.controller.createCount() != 0 ||
				agent.followupCount() != 0 || fixture.commitCount() != 0 {
				t.Fatal("an archived target delivers nothing")
			}
			if fixture.runtime.IsExecutionActive(fixture.current(0).Record.ID) {
				t.Fatal("a refused run holds no slot")
			}
		})
	}
}

func TestTargetsKeepADueTaskWhileItsTargetIsArchived(t *testing.T) {
	for _, kind := range []string{TargetSession, TargetNewOnce, TargetNew} {
		t.Run(kind, func(t *testing.T) {
			harness := boot(t, t.TempDir(), nil)
			target := ScheduleTarget{Kind: TargetSession, SessionID: "target"}
			switch kind {
			case TargetNew:
				target = ScheduleTarget{Kind: kind, Create: &ScheduleSessionCreateSpec{}}
			case TargetNewOnce:
				target = ScheduleTarget{Kind: kind, SessionID: "target", Create: &ScheduleSessionCreateSpec{}}
			}
			var fields func(*ScheduleTask)
			if kind == TargetNew {
				fields = func(task *ScheduleTask) { task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "target"} }
			}
			tasks := []ScheduleTask{targetTask(t, harness, target, "", fields)}
			fixture := bootWithTasks(t, tasks, targetsLimits, false)
			agent := agentFor(t, fixture.harness.ctx, "target", nil)
			fixture.putAgent("target", agent)
			fixture.workspace.setArchived("target")

			fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
			fixture.drive(func() bool {
				return strings.Contains(strings.Join(fixture.harness.warnings(), "\n"), "were not acknowledged")
			})
			if agent.followupCount() != 0 || fixture.harness.controller.createCount() != 0 {
				t.Fatal("an archived target delivers nothing")
			}
			current := fixture.current(0)
			if current.Status != StatusActive || current.LastDelivery != nil {
				t.Fatalf("unexpected task: %+v", current)
			}
			fixture.workspace.clearArchive()
			fixture.drive(func() bool { return agent.followupCount() == 1 })
			current = fixture.current(0)
			if current.Status != StatusEnded || current.LastDelivery == nil ||
				current.LastDelivery.TargetSessionID != "target" {
				t.Fatalf("unexpected task: %+v", current)
			}
		})
	}
}

func TestTargetsRunAFreshSessionWhileAnEarlierReminderWaitsInAnArchivedSession(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	earlier := llmCreateUserMessage("Do work")
	receipt := receiptOf("2026-09-15T22:00:00.000Z", "2026-09-15T22:00:00.000Z", earlierID(earlier), "previous")
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", withHistory(receipt, "Do work"))}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	waiting := agentFor(t, fixture.harness.ctx, "previous", nil)
	waiting.setStatus(coreagent.StatusRunning)
	waiting.setInbox(&stubInbox{nextTurn: []llm.Message{earlier}})
	fixture.putAgent("previous", waiting)
	fixture.workspace.setArchived("previous")

	result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID)
	if err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}
	if fixture.harness.controller.createCount() != 1 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
	current := fixture.current(0)
	if current.LastDelivery == nil || current.LastDelivery.TargetSessionID == "previous" {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
}

func TestTargetsReuseAPendingPerRunIdentityWithBothCreationFields(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness,
		ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work"), AgentPreset: stringPtr("minimal")}},
		"", func(task *ScheduleTask) {
			task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "pending"}
		})}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	calls := fixture.harness.controller.created()
	if len(calls) != 1 || string(calls[0].SessionID) != "pending" ||
		calls[0].Cwd == nil || *calls[0].Cwd != "/work" || calls[0].AgentPreset != "minimal" {
		t.Fatalf("unexpected creations: %+v", calls)
	}
	if current := fixture.current(0); current.LastDelivery.TargetSessionID != "pending" {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
}

func TestTargetsReuseAPendingNewSessionIdentityForALaterManualRetry(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY", func(task *ScheduleTask) {
			task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "pending-manual"}
		})}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	fixture.setTime(mustMillis(t, "2026-09-16T00:10:00.000Z"))
	if result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID); err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}
	calls := fixture.harness.controller.created()
	if len(calls) != 1 || string(calls[0].SessionID) != "pending-manual" {
		t.Fatalf("unexpected creations: %+v", calls)
	}
	if current := fixture.current(0); current.LastDelivery.TargetSessionID != "pending-manual" {
		t.Fatalf("unexpected receipt: %+v", current.LastDelivery)
	}
}

func TestTargetsRetryAFailedReceiptWriteInTheCreatedSession(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness,
		ScheduleTarget{Kind: TargetNewOnce, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work")}}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	failures := 1
	commit := fixture.commitHook()
	fixture.setCommit(func(next ScheduleTask) error {
		if failures > 0 {
			failures--
			return errors.New("task write failed")
		}
		return commit(next)
	})

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool {
		return strings.Contains(strings.Join(fixture.harness.warnings(), "\n"), "were not acknowledged")
	})
	current := fixture.current(0)
	if current.Status != StatusActive || current.Target.Kind != TargetNewOnce || current.Target.SessionID != "reserved" {
		t.Fatalf("unexpected task: %+v", current)
	}
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if fixture.agentOf("reserved").followupCount() != 2 {
		t.Fatalf("unexpected follow-ups %d", fixture.agentOf("reserved").followupCount())
	}
	if fixture.harness.controller.createCount() != 1 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
	current = fixture.current(0)
	if current.Target.Kind != TargetSession || current.Target.SessionID != "reserved" {
		t.Fatalf("unexpected target: %+v", current.Target)
	}
}

func TestTargetsCreateNoSessionOnAnOwnershipError(t *testing.T) {
	for _, source := range []string{"Web", "persistence"} {
		t.Run(source, func(t *testing.T) {
			harness := boot(t, t.TempDir(), nil)
			tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}}, "",
				func(task *ScheduleTask) { task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "pending"} })}
			fixture := bootWithTasks(t, tasks, targetsLimits, false)
			failure := gateway.NewRemoteError("session/writer-held", "another Host writes it", map[string]any{"sessionId": "pending"})
			_ = sessionpersistence.SessionAlreadyOwnedError{SessionID: "pending"}
			fixture.harness.controller.setResolve(func(string) sessioncontroller.ApiSessionAgentResult {
				return sessioncontroller.ApiSessionAgentResult{Error: failure}
			})

			_, err := fixture.runtime.RunNow(fixture.current(0).Record.ID)
			if err == nil || !strings.Contains(err.Error(), "another Host writes it") {
				t.Fatalf("unexpected failure %v", err)
			}
			fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
			fixture.drive(func() bool {
				return strings.Contains(strings.Join(fixture.harness.warnings(), "\n"), "were not acknowledged")
			})
			if fixture.harness.controller.createCount() != 0 || fixture.commitCount() != 0 {
				t.Fatal("an ownership error creates nothing")
			}
			current := fixture.current(0)
			if current.Status != StatusActive || current.PendingDelivery == nil ||
				current.PendingDelivery.TargetSessionID != "pending" {
				t.Fatalf("unexpected task: %+v", current)
			}
		})
	}
}

func TestTargetsRetryInTheCreatedSessionWhoseAgentDidNotResolve(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	failNext := true
	fixture.harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		if fixtureAgent := fixture.agentOf(id); fixtureAgent != nil && !failNext {
			return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
		}
		failNext = false
		return sessioncontroller.ApiSessionAgentResult{Error: gateway.NewRemoteError(
			"session/writer-held", "another Host writes it", map[string]any{"sessionId": id})}
	})

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool {
		return strings.Contains(strings.Join(fixture.harness.warnings(), "\n"), "were not acknowledged")
	})
	reserved := fixture.current(0).PendingDelivery.TargetSessionID
	if fixture.agentOf(reserved) == nil || fixture.agentOf(reserved).followupCount() != 0 {
		t.Fatal("the unresolved Agent receives nothing")
	}
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if fixture.harness.controller.createCount() != 1 {
		t.Fatalf("unexpected creations %d", fixture.harness.controller.createCount())
	}
	if fixture.agentOf(reserved).followupCount() != 1 {
		t.Fatal("the retry delivers to the created Session")
	}
}

func TestTargetsDeliverTheLatestOccurrenceAfterAResolutionSpanningPeriods(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetSession, SessionID: "target"},
		"DTSTART:20260916T000001Z\nRRULE:FREQ=MINUTELY", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	agent := agentFor(t, fixture.harness.ctx, "target", nil)
	fixture.putAgent("target", agent)
	first := true
	fixture.harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		if first {
			first = false
			fixture.setTime(mustMillis(t, "2026-09-16T00:03:30.000Z"))
		}
		if fixtureAgent := fixture.agentOf(id); fixtureAgent != nil {
			return sessioncontroller.ApiSessionAgentResult{Agent: fixtureAgent}
		}
		return sessioncontroller.ApiSessionAgentResult{Error: notFoundError(id)}
	})

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return agent.followupCount() == 1 })
	current := fixture.current(0)
	if current.Status != StatusActive || current.Record.ScheduledAt != "2026-09-16T00:04:01.000Z" ||
		current.LastDelivery.ScheduledAt != "2026-09-16T00:03:01.000Z" {
		t.Fatalf("unexpected task: %+v", current)
	}
}

func TestTargetsJoinTheWorkspaceAndNameACreatedSession(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness,
		ScheduleTarget{Kind: TargetNewOnce, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work")}}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	joined := &fakeWorkspace{}
	fixture.workspace.resolve = func(path string) (WorkspaceAttacher, error) {
		if path == "/missing" {
			return nil, errors.New("ENOENT: /missing")
		}
		if path == "/work" {
			return joined, nil
		}
		return nil, nil
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if joined.attachmentCount() != 1 || joined.attached[0] != "reserved" {
		t.Fatalf("unexpected attachments: %+v", joined.attached)
	}
	if title := fixture.titles.titleOf(fixture.agentOf("reserved").Session()); title != "Task" {
		t.Fatalf("unexpected title %q", title)
	}
	if fixture.agentOf("reserved").followupCount() != 1 {
		t.Fatal("delivery still ran")
	}
}

func TestTargetsNameEachPerOccurrenceSessionWithItsLaunchMinute(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness, ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		"DTSTART;TZID=Asia/Shanghai:20260916T080001\nRRULE:FREQ=DAILY", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).LastDelivery != nil })
	first := fixture.current(0).LastDelivery.TargetSessionID
	if title := fixture.titles.titleOf(fixture.agentOf(first).Session()); title != "Task · 2026-09-16 08:00" {
		t.Fatalf("unexpected title %q", title)
	}
	fixture.setTime(mustMillis(t, "2026-09-16T05:42:10.000Z"))
	if result, err := fixture.runtime.RunNow(fixture.current(0).Record.ID); err != nil || !result.Admitted {
		t.Fatalf("unexpected run: %+v %v", result, err)
	}
	second := fixture.current(0).LastDelivery.TargetSessionID
	if title := fixture.titles.titleOf(fixture.agentOf(second).Session()); title != "Task · 2026-09-16 13:42" {
		t.Fatalf("unexpected title %q", title)
	}
	// A Session without a requested directory uses the Host directory and
	// joins no Workspace.
	if calls := fixture.workspace.resolveCalls(); len(calls) != 0 {
		t.Fatalf("unexpected lookups: %+v", calls)
	}
}

func TestTargetsDeliverToTheSessionAnEarlierAttemptCreatedAndKeepItsTitle(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness,
		ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work")}}, "",
		func(task *ScheduleTask) { task.PendingDelivery = &SchedulePendingDelivery{TargetSessionID: "pending"} })}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	joined := &fakeWorkspace{}
	fixture.workspace.resolve = func(path string) (WorkspaceAttacher, error) { return joined, nil }
	agent := agentFor(t, fixture.harness.ctx, "pending", nil)
	fixture.putAgent("pending", agent)
	if _, err := fixture.titles.Rename(agent.Session(), "Earlier name"); err != nil {
		t.Fatal(err)
	}

	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if fixture.harness.controller.createCount() != 0 {
		t.Fatal("an existing reserved Session is reused")
	}
	if title := fixture.titles.titleOf(agent.Session()); title != "Earlier name" {
		t.Fatalf("unexpected title %q", title)
	}
	if joined.attachmentCount() != 1 || joined.attached[0] != "pending" {
		t.Fatalf("unexpected attachments: %+v", joined.attached)
	}
	if agent.followupCount() != 1 {
		t.Fatal("delivery still ran")
	}
}

func TestTargetsLeaveACreatedSessionOutsideEveryWorkspace(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	tasks := []ScheduleTask{targetTask(t, harness,
		ScheduleTarget{Kind: TargetNewOnce, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/elsewhere")}}, "", nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	calls := fixture.workspace.resolveCalls()
	if len(calls) != 1 || calls[0] != "/elsewhere" {
		t.Fatalf("unexpected lookups: %+v", calls)
	}
	if title := fixture.titles.titleOf(fixture.agentOf("reserved").Session()); title != "Task" {
		t.Fatalf("unexpected title %q", title)
	}
}

func TestTargetsDeliverWhenTheWorkspaceJoinAndTheNamingFail(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	record, err := CreateRRuleScheduleRecord("task", "\u200b", "Do work",
		"DTSTART:20260916T000001Z\nRRULE:FREQ=DAILY;COUNT=1", harness.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	tasks := []ScheduleTask{taskValue(t, record,
		ScheduleTarget{Kind: TargetNewOnce, SessionID: "reserved", Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/missing")}}, nil)}
	fixture := bootWithTasks(t, tasks, targetsLimits, false)
	fixture.workspace.resolve = func(path string) (WorkspaceAttacher, error) {
		return nil, errors.New("ENOENT: /missing")
	}
	fixture.setTime(mustMillis(t, "2026-09-16T00:00:01.000Z"))
	fixture.drive(func() bool { return fixture.current(0).Status == StatusEnded })
	if fixture.agentOf("reserved").followupCount() != 1 {
		t.Fatal("delivery still ran")
	}
	if title := fixture.titles.titleOf(fixture.agentOf("reserved").Session()); title != "" {
		t.Fatalf("unexpected title %q", title)
	}
	warnings := strings.Join(fixture.harness.warnings(), "\n")
	if !strings.Contains(warnings, "did not join the Workspace at /missing") ||
		!strings.Contains(warnings, "was not named") {
		t.Fatalf("unexpected warnings: %s", warnings)
	}
}

// commitHook returns the current commit function.
func (f *targetsFixture) commitHook() func(ScheduleTask) error { return f.commit }

// setCommit replaces the commit function.
func (f *targetsFixture) setCommit(hook func(ScheduleTask) error) {
	f.runtime.SetCommit(hook)
	f.commit = hook
}

// llmCreateUserMessage builds one Schedule-sourced user message.
func llmCreateUserMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "schedule"})
}

// earlierID reports the message identity.
func earlierID(message llm.Message) string { return string(message.ID) }
