// Port of DSH packages/schedule/schedule/tests/plugin.spec.ts.
//
// The spec is written against service lifetime: the Session activation
// provider appears and disappears while the Host runs, the Schedule service
// mounts and unmounts, and the archive-admission contribution is observed
// through the real Workspace dispatch. The Go fixtures for the first two live
// in lifecycle_harness_test.go (testControllerRow / testScheduleRow); the
// Workspace registry is mounted for the cases that dispatch
// `workspace/session-activity` and `workspace/session-stop`.

package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// pluginClockStart is DSH's frozen test clock.
const pluginClockStart = "2026-09-16T00:00:00.000Z"

// pluginCreateTime is the canonical creation instant of a fresh task.
const pluginCreateTime = "2026-09-16T00:00:00.000Z"

// pluginCreate arms one task and returns its catalog entry.
func pluginCreate(t *testing.T, h *scheduleHarness, title string, timing string, target *ScheduleTargetRequest, actor *string) ScheduleCatalogEntry {
	t.Helper()
	entry, err := h.service.Create(ScheduleCreateRequest{
		Title: title, Prompt: title, Timing: timingFromJSON(t, timing), Target: target,
	}, actor)
	if err != nil {
		t.Fatalf("create %q: %v", title, err)
	}
	// The create requests a drive; settle it so an armed timer is the only
	// outstanding wakeup (DSH awaits the create's microtasks).
	h.drain(t)
	return entry
}

// pluginSessionTarget builds one Session destination.
func pluginSessionTarget(id string) *ScheduleTargetRequest {
	return &ScheduleTargetRequest{Kind: TargetSession, SessionID: id}
}

// pluginActor is the string pointer form of an acting Session.
func pluginActor(id string) *string { return &id }

// pluginCreatedValue is the stored value of a task the management API created
// at the test clock and never delivered (DSH `createdValue`).
func pluginCreatedValue(entry ScheduleCatalogEntry, sessionID string) ScheduleTask {
	return ScheduleTask{
		Record:             entry.ScheduleRecord,
		Target:             ScheduleTarget{Kind: TargetSession, SessionID: sessionID},
		InvolvedSessionIDs: []string{sessionID},
		Status:             StatusActive,
		CreatedAt:          pluginCreateTime,
		UpdatedAt:          pluginCreateTime,
		DeliveryHistory:    ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{}},
	}
}

// pluginStoredTask reads one stored row from the running service's table.
func pluginStoredTask(t *testing.T, h *scheduleHarness, id string) ScheduleTask {
	t.Helper()
	task, ok, err := taskTable(t, h).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("task %q is not stored", id)
	}
	return task
}

// pluginActiveIDs lists the active task identities.
func pluginActiveIDs(t *testing.T, h *scheduleHarness) []string {
	t.Helper()
	active := true
	page, err := h.service.List(ScheduleListRequest{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

// pluginCatalogTitles lists the catalog titles in catalog order.
func pluginCatalogTitles(t *testing.T, h *scheduleHarness) []string {
	t.Helper()
	entries, err := h.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	titles := make([]string, 0, len(entries))
	for _, entry := range entries {
		titles = append(titles, entry.Title)
	}
	return titles
}

// pluginCode reports the SourceError code of err, or "" for another failure.
func pluginCode(err error) SourceErrorCode {
	var source *SourceError
	if errors.As(err, &source) {
		return source.Code
	}
	return ""
}

// pluginRequireSource fails unless err carries code.
func pluginRequireSource(t *testing.T, err error, code SourceErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got success", code)
	}
	if got := pluginCode(err); got != code {
		t.Fatalf("expected %s, got %v (code %q)", code, err, got)
	}
}

// writeTrap rejects one armed write primitive (DSH
// `MemoryMediaPool.failNextWrites = 1`); arming after the setup keeps the
// failure on the write under test.
type writeTrap struct {
	mu   sync.Mutex
	fail bool
}

// arm rejects the next write primitive.
func (w *writeTrap) arm() {
	w.mu.Lock()
	w.fail = true
	w.mu.Unlock()
}

// consume reports whether this write is the injected failure.
func (w *writeTrap) consume() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.fail {
		return nil
	}
	w.fail = false
	return errors.New("injected write failure")
}

// hooks turns the trap into the harness backend hooks.
func (w *writeTrap) hooks() *gateHooks {
	return &gateHooks{
		putRecord:     func(string, string) error { return w.consume() },
		deleteRecord:  func(string, string) error { return w.consume() },
		deleteRecords: func(string, []string) error { return w.consume() },
	}
}

// pluginBoot mounts the harness the plugin spec expects: every inspected
// Session is stored unless a case overrides the observation.
func pluginBoot(t *testing.T, withController bool) *scheduleHarness {
	t.Helper()
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: withController, everySessionStored: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// pluginBootSeeded mounts the harness with pre-existing rows.
func pluginBootSeeded(t *testing.T, tasks []ScheduleTask) *scheduleHarness {
	t.Helper()
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: true, everySessionStored: true, seeded: tasks,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPluginValidatesUnloadedTargetsAndRefusesNewDestinations(t *testing.T) {
	h := pluginBoot(t, false)
	h.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		if id == "unloaded" {
			return nil, nil
		}
		return storedSessionOf(id, nil), nil
	})
	timing := `{"kind":"after","after_seconds":60}`
	_, err := h.service.Create(ScheduleCreateRequest{
		Title: "Independent", Prompt: "Check later", Timing: timingFromJSON(t, timing),
		Target: pluginSessionTarget("unloaded"),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("unexpected failure: %v", err)
	}
	for _, target := range []*ScheduleTargetRequest{nil, {Kind: TargetNewOnce}, {Kind: TargetNew}} {
		_, err := h.service.Create(ScheduleCreateRequest{
			Title: "Independent", Prompt: "Check later", Timing: timingFromJSON(t, timing), Target: target,
		}, nil)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeInvalidRule || !strings.Contains(input.Message, "choose an existing Session target") {
			t.Fatalf("%+v: unexpected failure: %v", target, err)
		}
	}
	if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
	created := pluginCreate(t, h, "Independent", timing, pluginSessionTarget("existing"), nil)
	if created.Target.Kind != TargetSession || created.Target.SessionID != "existing" {
		t.Fatalf("unexpected target: %+v", created.Target)
	}
}

func TestPluginDeliversOverdueTasksWhenTheControllerMountsAndRemounts(t *testing.T) {
	h := bootLifecycle(t, t.TempDir(), nil, nil, false)
	agent := agentFor(t, h.ctx, "web-controller", nil)
	registerAgent(t, h.ctx, agent)
	h.controller.setAgent(string(agent.ID()), agent)
	h.addStoredSession(string(agent.ID()))
	sessionID := string(agent.ID())
	create := func(title string) ScheduleCatalogEntry {
		return pluginCreate(t, h, title, `{"kind":"after","after_seconds":1}`,
			pluginSessionTarget(sessionID), pluginActor(sessionID))
	}
	create("First")
	h.advance(t, 2000)
	if got := agent.followupCount(); got != 0 {
		t.Fatalf("delivered %d reminders without a provider", got)
	}
	controller := h.mountController(t)
	waitFor(t, func() bool { return agent.followupCount() == 1 })
	waitFor(t, func() bool { return len(pluginActiveIDs(t, h)) == 0 })
	if err := controller.Dispose(); err != nil {
		t.Fatal(err)
	}
	// A provider that unloads stops the delivery path until a new one binds.
	create("Second")
	h.advance(t, 2000)
	if got := agent.followupCount(); got != 1 {
		t.Fatalf("delivered %d reminders without a provider", got)
	}
	h.mountController(t)
	waitFor(t, func() bool { return agent.followupCount() == 2 })
	waitFor(t, func() bool { return len(pluginActiveIDs(t, h)) == 0 })
}

func TestPluginDoesNotResumeDeliveryAfterScheduleUnload(t *testing.T) {
	h := bootLifecycle(t, t.TempDir(), nil, nil, false)
	agent := agentFor(t, h.ctx, "unloaded-schedule", nil)
	registerAgent(t, h.ctx, agent)
	h.controller.setAgent(string(agent.ID()), agent)
	h.addStoredSession(string(agent.ID()))
	sessionID := string(agent.ID())
	pluginCreate(t, h, "Stopped", `{"kind":"after","after_seconds":1}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	h.disposeService(t)
	h.mountController(t)
	h.clock.Advance(t, 2000)
	h.settle()
	if count := h.controller.resolveCount(); count != 0 {
		t.Fatalf("resolved %d Sessions after Schedule unloaded", count)
	}
	if got := agent.followupCount(); got != 0 {
		t.Fatalf("delivered %d reminders after Schedule unloaded", got)
	}
}

func TestPluginKeepsAnActiveTaskWhenTheControllerRefusesRestoration(t *testing.T) {
	h := pluginBoot(t, true)
	h.controller.setResolve(func(string) sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{
			Error: gateway.NewRemoteError("gateway/internal", "Web restoration unavailable", nil),
		}
	})
	sessionID := "refused-web-restoration"
	record := pluginCreate(t, h, "Keep", `{"kind":"after","after_seconds":1}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	h.advance(t, 1000)
	if count := h.controller.resolveCount(); count != 1 {
		t.Fatalf("resolved %d times", count)
	}
	joined := strings.Join(h.warnings(), "\n")
	if !strings.Contains(joined, "Web restoration unavailable") {
		t.Fatalf("missing restoration warning: %v", h.warnings())
	}
	if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
		t.Fatalf("the refused task changed: %v", ids)
	}
}

func TestPluginInitializesANewTaskWithEmptyKnownDeliveryHistory(t *testing.T) {
	h := pluginBoot(t, true)
	sessionID := "new-history"
	record := pluginCreate(t, h, "Later", `{"kind":"after","after_seconds":60}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	stored := pluginStoredTask(t, h, record.ID)
	expected := pluginCreatedValue(record, sessionID)
	if !reflect.DeepEqual(stored, expected) {
		t.Fatalf("stored value\n got %+v\nwant %+v", stored, expected)
	}
}

func TestPluginReturnsAnEmptyCatalogWithoutActiveReminders(t *testing.T) {
	h := pluginBoot(t, true)
	entries, err := h.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected catalog: %+v", entries)
	}
}

// pluginEnsureSession creates one live Session once.
func pluginEnsureSession(t *testing.T, h *scheduleHarness, id string) {
	t.Helper()
	store, ok := cordis.Get(h.ctx, session.Key)
	if !ok || store == nil {
		t.Fatal("session store missing")
	}
	if _, live := store.Get(session.SessionID(id)); live {
		return
	}
	agentFor(t, h.ctx, id, nil)
}

// pluginActivity dispatches the archive-admission waterfall for one Session,
// with a delegated outer provider that reports a `turn` like DSH's fixture.
func pluginActivity(t *testing.T, h *scheduleHarness, sessionID string) []workspace.SessionActivity {
	t.Helper()
	activity, err := workspace.SessionActivityOf(h.ctx, session.SessionID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	return activity
}

func TestPluginReportsAndStopsActiveRemindersForAnExistingSession(t *testing.T) {
	for _, kind := range []string{TargetSession, TargetNewOnce} {
		t.Run(kind, func(t *testing.T) {
			h, err := tryBootWith(t, bootOptions{
				root: t.TempDir(), withController: true, everySessionStored: true,
				mountWorkspace: true, asRow: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			// An outer provider reports its own turn, so the Schedule entry is
			// additive (DSH's delegated waterfall).
			if _, err := workspace.OnSessionActivity(h.ctx, func(_ context.Context, request workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
				rest, err := next()
				store, _ := cordis.Get(h.ctx, session.Key)
				if _, live := store.Get(request.SessionID); live {
					return append([]workspace.SessionActivity{{Kind: "turn"}}, rest...), err
				}
				return rest, err
			}); err != nil {
				t.Fatal(err)
			}
			sessionID := "archive-admission"
			if kind == TargetNewOnce {
				sessionID = "archive-admission-new-once"
			}
			// A Session without a Host task reports nothing of its own and still
			// delegates: the outer provider's `turn` is the only entry.
			plain := "archive-plain"
			pluginEnsureSession(t, h, plain)
			if activity := pluginActivity(t, h, plain); len(activity) != 1 || activity[0].Kind != "turn" {
				t.Fatalf("unexpected delegated activity: %+v", activity)
			}
			request := &ScheduleTargetRequest{Kind: kind}
			if kind == TargetSession {
				request = pluginSessionTarget(sessionID)
				pluginEnsureSession(t, h, sessionID)
			}
			created := pluginCreate(t, h, "Check the build", `{"kind":"after","after_seconds":3600}`,
				request, pluginActor(sessionID))
			if created.Target.Kind != kind {
				t.Fatalf("unexpected target kind %q", created.Target.Kind)
			}
			armed := created.Target.SessionID
			// The destination becomes a live Session before the archive request
			// (DSH `ctx.sessions.create(sessionId)`).
			pluginEnsureSession(t, h, armed)
			// The armed row is the reason to refuse the archive, and it names
			// what must stop.
			activity := pluginActivity(t, h, armed)
			if len(activity) != 2 || activity[0].Kind != "schedule" || len(activity[0].Items) != 1 ||
				activity[0].Items[0].ID != created.ID || activity[0].Items[0].Label != "Check the build" {
				t.Fatalf("unexpected archive activity: %+v", activity)
			}
			if cold := pluginActivity(t, h, "archive-cold"); len(cold) != 0 {
				t.Fatalf("an unarmed Session reported activity: %+v", cold)
			}
			// A stop request deletes the armed rows, so a second one has
			// nothing left to stop.
			if err := h.archiveSession(t, armed); err != nil {
				t.Fatal(err)
			}
			if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
				t.Fatalf("stop left tasks: %v", titles)
			}
			h.advance(t, 3_600_000)
			if count := h.controller.resolveCount(); count != 0 {
				t.Fatalf("a stopped task resolved %d Sessions", count)
			}
			if count := h.controller.createCount(); count != 0 {
				t.Fatalf("a stopped task created %d Sessions", count)
			}
			if err := h.archiveSession(t, armed); err != nil {
				t.Fatal(err)
			}
			if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
				t.Fatalf("a repeated stop left tasks: %v", titles)
			}
			// Disposal withdraws both listeners with the plugin.
			withdraw := "withdraw-target"
			pluginEnsureSession(t, h, withdraw)
			stopped := pluginCreate(t, h, "Withdraw", `{"kind":"after","after_seconds":3600}`,
				pluginSessionTarget(withdraw), nil)
			if activity := pluginActivity(t, h, withdraw); len(activity) != 2 || activity[0].Kind != "schedule" {
				t.Fatalf("the armed task is not reported: %+v", activity)
			}
			h.disposeService(t)
			if activity := pluginActivity(t, h, withdraw); len(activity) != 1 || activity[0].Kind != "turn" {
				t.Fatalf("the unloaded service still reports activity: %+v", activity)
			}
			if err := h.archiveSession(t, withdraw); err != nil {
				t.Fatal(err)
			}
			if text := readUnit(t, h.file); !strings.Contains(text, stopped.ID) {
				t.Fatalf("the unloaded service still stops tasks: %s", text)
			}
		})
	}
}

func TestPluginStopsASessionWhoseCreateWriteIsStillInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once bool
	hooks := &gateHooks{putRecord: func(table, key string) error {
		if table != "tasks" || once {
			return nil
		}
		once = true
		close(entered)
		<-release
		return nil
	}}
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: true, everySessionStored: true, hooks: hooks,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := "stop-while-creating"
	creating := make(chan error, 1)
	go func() {
		_, err := h.service.Create(ScheduleCreateRequest{
			Title: "Check the build", Prompt: "Check the build",
			Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60}`),
			Target: pluginSessionTarget(sessionID),
		}, pluginActor(sessionID))
		creating <- err
	}()
	<-entered
	stopping := make(chan error, 1)
	go func() { stopping <- h.service.stopSessionTasks(sessionID) }()
	select {
	case err := <-stopping:
		t.Fatalf("the stop settled while the create held the queue: %v", err)
	case <-stdtime.After(20 * stdtime.Millisecond):
	}
	close(release)
	if err := <-creating; err != nil {
		t.Fatal(err)
	}
	if err := <-stopping; err != nil {
		t.Fatal(err)
	}
	if ids := pluginActiveIDs(t, h); len(ids) != 0 {
		t.Fatalf("the stop saw nothing to delete: %v", ids)
	}
	if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
}

func TestPluginAnnouncesAStopFailureSoObserversReadTheCatalogAgain(t *testing.T) {
	batches := 0
	hooks := &gateHooks{deleteRecords: func(table string, keys []string) error {
		if table != "tasks" {
			return nil
		}
		batches++
		return errors.New("injected batch failure")
	}}
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: true, everySessionStored: true, hooks: hooks,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := "stop-partial"
	pluginCreate(t, h, "First", `{"kind":"after","after_seconds":60}`, pluginSessionTarget(sessionID), pluginActor(sessionID))
	pluginCreate(t, h, "Second", `{"kind":"after","after_seconds":60}`, pluginSessionTarget(sessionID), pluginActor(sessionID))
	before := h.changeCount()
	failure := h.service.stopSessionTasks(sessionID)
	if failure == nil || !strings.Contains(failure.Error(), "injected batch failure") {
		t.Fatalf("unexpected stop failure: %v", failure)
	}
	if batches != 1 {
		t.Fatalf("unexpected batch count: %d", batches)
	}
	// The batch may have landed some rows under unknown-state, so the service
	// announces the change before the rejection reaches the caller.
	if got := h.changeCount() - before; got != 1 {
		t.Fatalf("stop announced %d changes", got)
	}
	titles := pluginCatalogTitles(t, h)
	sort.Strings(titles)
	if !reflect.DeepEqual(titles, []string{"First", "Second"}) {
		t.Fatalf("unexpected catalog: %v", titles)
	}
}

func TestPluginRemovesTheWholeStopSetInOneBatchWrite(t *testing.T) {
	var batches [][]string
	hooks := &gateHooks{deleteRecords: func(table string, keys []string) error {
		if table == "tasks" {
			batches = append(batches, append([]string{}, keys...))
		}
		return nil
	}}
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: true, everySessionStored: true, hooks: hooks,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := "stop-one-batch"
	pluginCreate(t, h, "First", `{"kind":"after","after_seconds":60}`, pluginSessionTarget(sessionID), pluginActor(sessionID))
	pluginCreate(t, h, "Second", `{"kind":"after","after_seconds":60}`, pluginSessionTarget(sessionID), pluginActor(sessionID))
	if err := h.service.stopSessionTasks(sessionID); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Fatalf("unexpected batches: %v", batches)
	}
	if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
}

func TestPluginCatalogsPersistedRemindersAcrossColdSessions(t *testing.T) {
	firstSession := "cold-first"
	secondSession := "cold-second"
	now := mustMillis(t, pluginClockStart)
	recurring, err := CreateEveryScheduleRecord("schedule-z", "Repeat", 300, now, "Repeat")
	if err != nil {
		t.Fatal(err)
	}
	delayed, err := CreateAfterScheduleRecord("schedule-first", "Soon", 60, now, "Soon")
	if err != nil {
		t.Fatal(err)
	}
	absolute, err := CreateAtScheduleRecord("schedule-a", "At target",
		json.RawMessage(`"2026-09-16T00:05:00Z"`), now, "At target")
	if err != nil {
		t.Fatal(err)
	}
	rrule, err := CreateRRuleScheduleRecord("schedule-0", "Standalone", "Standalone",
		"DTSTART:20260916T000100Z\nRRULE:FREQ=DAILY", now)
	if err != nil {
		t.Fatal(err)
	}
	h := pluginBootSeeded(t, []ScheduleTask{
		boundValue(t, firstSession, recurring),
		boundValue(t, secondSession, delayed),
		boundValue(t, secondSession, absolute),
		taskValue(t, rrule, ScheduleTarget{Kind: TargetSession, SessionID: firstSession}, nil),
	})
	store, _ := cordis.Get(h.ctx, session.Key)
	if _, live := store.Get(session.SessionID(firstSession)); live {
		t.Fatal("the cold Session is live")
	}
	entries, err := h.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]ScheduleRecord, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.ScheduleRecord)
	}
	// A task without a Session-bound rule stays out of the Session-bound reads
	// even when it targets a listed Session; the order is target then identity.
	want := []ScheduleRecord{rrule, delayed, absolute, recurring}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog order\n got %+v\nwant %+v", got, want)
	}
	rest := taskEntries(t, h)
	byID := map[string]ScheduleRecord{}
	for _, task := range rest {
		byID[task.Record.ID] = task.Record
	}
	if !reflect.DeepEqual(byID[rrule.ID], rrule) {
		t.Fatalf("standalone rule changed: %+v", byID[rrule.ID])
	}
	if h.controller.resolveCount() != 0 {
		t.Fatal("cataloging resolved an Agent")
	}
	if h.persistence.statsCount() != 0 {
		t.Fatal("cataloging inspected a stored Session")
	}
	if h.flushCount() != 0 {
		t.Fatal("cataloging flushed a Session")
	}
	if agents, _ := cordis.Get(h.ctx, coreagent.Key); len(agents.List()) != 0 {
		t.Fatalf("cataloging registered Agents: %v", agents.List())
	}
	if _, live := store.Get(session.SessionID(firstSession)); live {
		t.Fatal("cataloging created a Session")
	}
}

func TestPluginListsAndDeletesAColdSessionTaskWithoutResolvingAnAgent(t *testing.T) {
	h := pluginBoot(t, true)
	sessionID := "cold"
	record := pluginCreate(t, h, "Later", `{"kind":"after","after_seconds":60}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
		t.Fatalf("unexpected list: %v", ids)
	}
	if entries, err := h.service.CatalogChecked(); err != nil || len(entries) != 1 || entries[0].ID != record.ID {
		t.Fatalf("unexpected catalog: %+v %v", entries, err)
	}
	if h.controller.resolveCount() != 0 {
		t.Fatal("listing resolved an Agent")
	}
	result, err := h.service.Edit(ScheduleEditRequest{ID: record.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, ok := result.(ScheduleDeleteResult); !ok || !deleted.Deleted || deleted.ID != record.ID {
		t.Fatalf("unexpected deletion: %+v", result)
	}
	if ids := pluginActiveIDs(t, h); len(ids) != 0 {
		t.Fatalf("unexpected list: %v", ids)
	}
	if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
	if h.controller.resolveCount() != 0 {
		t.Fatal("deleting resolved an Agent")
	}
}

func TestPluginDeletesATaskGloballyByID(t *testing.T) {
	h := pluginBoot(t, true)
	record := pluginCreate(t, h, "Shared", `{"kind":"every","every_seconds":300}`,
		pluginSessionTarget("owner"), nil)
	result, err := h.service.Edit(ScheduleEditRequest{ID: record.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, ok := result.(ScheduleDeleteResult); !ok || !deleted.Deleted {
		t.Fatalf("unexpected deletion: %+v", result)
	}
	if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
}

func TestPluginAllocatesDifferentIdentitiesAndRejectsConflictingSelectors(t *testing.T) {
	h := pluginBoot(t, true)
	a := pluginCreate(t, h, "A", `{"kind":"after","after_seconds":1}`,
		pluginSessionTarget("a"), pluginActor("a"))
	b := pluginCreate(t, h, "B", `{"kind":"at","at":"2026-09-17T00:00:00Z"}`,
		pluginSessionTarget("b"), pluginActor("b"))
	if a.ID == b.ID {
		t.Fatal("two creations allocated the same identity")
	}
	_, err := h.service.Create(ScheduleCreateRequest{
		Title: "invalid", Prompt: "invalid",
		Timing: timingFromJSON(t, `{"kind":"at","at":"2026-09-17T00:00:00Z","after_seconds":1}`),
		Target: pluginSessionTarget("a"),
	}, pluginActor("a"))
	if err == nil || !strings.Contains(err.Error(), "timing must contain exactly") {
		t.Fatalf("unexpected failure: %v", err)
	}
	result, err := h.service.Edit(ScheduleEditRequest{ID: "missing", Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if miss, ok := result.(ScheduleNotFoundResult); !ok || miss.Code != CodeScheduleNotFound || miss.ID != "missing" {
		t.Fatalf("unexpected miss: %+v", result)
	}
}

func TestPluginStoresACalendarReminderForTheCreatingSession(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   string
		timing string
		at     string
	}{
		{"weekly", "weekly", `{"kind":"weekly","weekly":{"time":"09:00:00","time_zone":"UTC","weekdays":[1,5]}}`, "2026-09-18T09:00:00.000Z"},
		{"cron", "cron", `{"kind":"cron","cron":{"expression":"0 9 * * 1-5","time_zone":"UTC"}}`, "2026-09-16T09:00:00.000Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := pluginBoot(t, true)
			sessionID := "calendar"
			record := pluginCreate(t, h, "Standup", test.timing, pluginSessionTarget(sessionID), pluginActor(sessionID))
			if record.Kind != test.kind || record.ScheduledAt != test.at {
				t.Fatalf("unexpected record: %+v", record.ScheduleRecord)
			}
			if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
				t.Fatalf("unexpected list: %v", ids)
			}
		})
	}
}

func TestPluginRejectsCombinedSelectors(t *testing.T) {
	daily := []struct {
		name   string
		timing string
	}{
		{"after", `{"kind":"after","after_seconds":60,"daily":{"time":"23:00:00","time_zone":"Asia/Shanghai"}}`},
		{"at", `{"kind":"at","at":"2026-09-17T00:00:00Z","daily":{"time":"23:00:00","time_zone":"Asia/Shanghai"}}`},
		{"every", `{"kind":"every","every_seconds":300,"daily":{"time":"23:00:00","time_zone":"Asia/Shanghai"}}`},
	}
	for _, test := range daily {
		t.Run("daily/"+test.name, func(t *testing.T) {
			h := pluginBoot(t, true)
			_, err := h.service.Create(ScheduleCreateRequest{
				Title: "Conflicting rule", Prompt: "Conflicting rule", Timing: timingFromJSON(t, test.timing),
				Target: pluginSessionTarget("daily-conflict"),
			}, pluginActor("daily-conflict"))
			if err == nil || !strings.Contains(err.Error(), "timing must contain exactly") {
				t.Fatalf("unexpected failure: %v", err)
			}
			if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
				t.Fatalf("unexpected catalog: %v", titles)
			}
			if h.controller.resolveCount() != 0 {
				t.Fatal("a rejected rule resolved an Agent")
			}
		})
	}
	weekly := []struct {
		name   string
		timing string
	}{
		{"after", `{"kind":"after","after_seconds":60,"weekly":{"time":"09:00:00","time_zone":"Asia/Shanghai","weekdays":[1,3]}}`},
		{"at", `{"kind":"at","at":"2026-09-17T00:00:00Z","weekly":{"time":"09:00:00","time_zone":"Asia/Shanghai","weekdays":[1,3]}}`},
		{"every", `{"kind":"every","every_seconds":300,"weekly":{"time":"09:00:00","time_zone":"Asia/Shanghai","weekdays":[1,3]}}`},
		{"daily", `{"kind":"daily","daily":{"time":"23:00:00","time_zone":"Asia/Shanghai"},"weekly":{"time":"09:00:00","time_zone":"Asia/Shanghai","weekdays":[1,3]}}`},
	}
	for _, test := range weekly {
		t.Run("weekly/"+test.name, func(t *testing.T) {
			h := pluginBoot(t, true)
			_, err := h.service.Create(ScheduleCreateRequest{
				Title: "Conflicting rule", Prompt: "Conflicting rule", Timing: timingFromJSON(t, test.timing),
				Target: pluginSessionTarget("weekly-conflict"),
			}, pluginActor("weekly-conflict"))
			if err == nil || !strings.Contains(err.Error(), "timing must contain exactly") {
				t.Fatalf("unexpected failure: %v", err)
			}
			if titles := pluginCatalogTitles(t, h); len(titles) != 0 {
				t.Fatalf("unexpected catalog: %v", titles)
			}
			if h.controller.resolveCount() != 0 {
				t.Fatal("a rejected rule resolved an Agent")
			}
		})
	}
}

func TestPluginNotifiesOnlySuccessfulDurableChanges(t *testing.T) {
	trap := &writeTrap{}
	h, err := tryBootWith(t, bootOptions{
		root: t.TempDir(), withController: true, everySessionStored: true, hooks: trap.hooks(),
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := "stored"
	record := pluginCreate(t, h, "Keep", `{"kind":"after","after_seconds":60}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	before := h.changeCount()
	trap.arm()
	_, err = h.service.Edit(ScheduleEditRequest{ID: record.ID, Action: EditDelete}, nil)
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("unexpected deletion result: %v", err)
	}
	if got := h.changeCount() - before; got != 0 {
		t.Fatalf("a failed delete announced %d changes", got)
	}
	if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
		t.Fatalf("a failed delete changed the task: %v", ids)
	}
}

func TestPluginContainsAThrowingChangeListener(t *testing.T) {
	capture := installSlog(t)
	h := pluginBoot(t, true)
	// DSH's `vi.spyOn(ctx.logger, 'warn')` records the containment warning;
	// the Go listener panics and emitChanged converts it.
	if _, err := h.ctx.On(EvChanged, func([]cordis.Value) cordis.EventResult {
		panic("observer failed")
	}); err != nil {
		t.Fatal(err)
	}
	sessionID := "throwing-listener"
	record := pluginCreate(t, h, "Still stored", `{"kind":"after","after_seconds":60}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	h.advance(t, 0)
	if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
		t.Fatalf("the task did not survive: %v", ids)
	}
	stored := pluginStoredTask(t, h, record.ID)
	if expected := pluginCreatedValue(record, sessionID); !reflect.DeepEqual(stored, expected) {
		t.Fatalf("stored value\n got %+v\nwant %+v", stored, expected)
	}
	if count := h.clock.timerCount(); count != 1 {
		t.Fatalf("unexpected timers: %d", count)
	}
	// The kernel contains synchronous listener panics at the dispatch boundary
	// and reports them through `log/slog`; DSH's `emitChanged` catches them
	// itself and warns. The containment is the contract, and the diagnostic
	// still names the observer failure.
	found := false
	for _, record := range capture.captured() {
		if strings.Contains(record.msg, "event listener panicked") && strings.Contains(record.attrs["panic"], "observer failed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing containment diagnostic: %+v (warnings %v)", capture.captured(), h.warnings())
	}
}

func TestPluginContainsAThrowingChangeListenerAtDeliveryFinish(t *testing.T) {
	capture := installSlog(t)
	h := pluginBoot(t, true)
	if _, err := h.ctx.On(EvChanged, func([]cordis.Value) cordis.EventResult {
		panic("observer failed")
	}); err != nil {
		t.Fatal(err)
	}
	sessionID := "throwing-finish"
	agent := agentFor(t, h.ctx, sessionID, nil)
	registerAgent(t, h.ctx, agent)
	h.controller.setAgent(sessionID, agent)
	pluginCreate(t, h, "Recurring", `{"kind":"every","every_seconds":300}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	h.advance(t, 300_000)
	if got := agent.followupCount(); got != 1 {
		t.Fatalf("delivered %d reminders", got)
	}
	// The creation, the receipt write, and the end of the target Agent's
	// execution each reach the listener.
	if count := h.clock.timerCount(); count != 1 {
		t.Fatalf("unexpected timers: %d", count)
	}
	h.advance(t, 300_000)
	if got := agent.followupCount(); got != 2 {
		t.Fatalf("delivered %d reminders", got)
	}
	// The creation, the receipt write, and the end of the target Agent's
	// execution each reach the listener.
	contained := 0
	for _, record := range capture.captured() {
		if strings.Contains(record.msg, "event listener panicked") {
			contained++
		}
	}
	if contained != 5 {
		t.Fatalf("unexpected containment count %d: %+v", contained, capture.captured())
	}
}

// --- retained Schedule delivery (DSH `describe('retained Schedule delivery')`) ---

func TestPluginRetainsEndedTasksThroughRestart(t *testing.T) {
	root := t.TempDir()
	first := bootLifecycle(t, root, nil, nil, true)
	first.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return storedSessionOf(id, nil), nil
	})
	sessionID := "retained"
	agent := agentFor(t, first.ctx, sessionID, nil)
	registerAgent(t, first.ctx, agent)
	first.controller.setAgent(sessionID, agent)
	record := pluginCreate(t, first, "Retain me", `{"kind":"after","after_seconds":1}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	first.advance(t, 1000)
	if got := agent.followupCount(); got != 1 {
		t.Fatalf("delivered %d reminders", got)
	}
	followupID := string(agent.followupMessages()[0].ID)
	entries, err := first.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("unexpected catalog: %+v", entries)
	}
	catalogued := entries[0]
	if catalogued.Status != StatusEnded || catalogued.LastDelivery == nil ||
		catalogued.LastDelivery.MessageID != followupID ||
		catalogued.LastDelivery.ScheduledAt != record.ScheduledAt ||
		catalogued.LastDelivery.DeliveredAt != "2026-09-16T00:00:01.000Z" ||
		catalogued.Target.Kind != TargetSession || catalogued.Target.SessionID != sessionID {
		t.Fatalf("unexpected retained entry: %+v", catalogued)
	}
	if ids := pluginActiveIDs(t, first); len(ids) != 0 {
		t.Fatalf("an ended task stayed active: %v", ids)
	}
	if err := first.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	second, err := tryBootLifecycle(t, root, nil, nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	second.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return storedSessionOf(id, nil), nil
	})
	second.advance(t, 86_400_000)
	reopened, err := second.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened) != 1 {
		t.Fatalf("unexpected catalog after restart: %+v", reopened)
	}
	// The execution and floor observations are per-runtime; everything else
	// survives byte for byte.
	got := reopened[0]
	got.ExecutionActive = false
	got.DeliveryFloorEndsAt = ""
	want := catalogued
	want.ExecutionActive = false
	want.DeliveryFloorEndsAt = ""
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restart changed the ended task\n got %+v\nwant %+v", got, want)
	}
	if ids := pluginActiveIDs(t, second); len(ids) != 0 {
		t.Fatalf("restart rearmed the task: %v", ids)
	}
	if second.controller.resolveCount() != 0 {
		t.Fatal("restart resolved an Agent")
	}
	if second.flushCount() != 0 {
		t.Fatal("restart flushed a Session")
	}
	history, err := second.service.History(ScheduleDeliveryHistoryRequest{ID: record.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	page, ok := history.(ScheduleDeliveryHistoryPage)
	if !ok || len(page.Records) != 1 || page.Records[0].Prompt == nil || *page.Records[0].Prompt != "Retain me" {
		t.Fatalf("unexpected history: %+v", history)
	}
	deleted, err := second.service.Edit(ScheduleEditRequest{ID: record.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, ok := deleted.(ScheduleDeleteResult); !ok || !outcome.Deleted {
		t.Fatalf("unexpected deletion: %+v", deleted)
	}
	if titles := pluginCatalogTitles(t, second); len(titles) != 0 {
		t.Fatalf("unexpected catalog: %v", titles)
	}
	missing, err := second.service.History(ScheduleDeliveryHistoryRequest{ID: record.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if miss, ok := missing.(ScheduleDeliveryHistoryMiss); !ok || miss.Code != CodeScheduleNotFound {
		t.Fatalf("unexpected history miss: %+v", missing)
	}
	if err := second.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	third, err := tryBootLifecycle(t, root, nil, nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if titles := pluginCatalogTitles(t, third); len(titles) != 0 {
		t.Fatalf("unexpected catalog after the third open: %v", titles)
	}
	if ids := pluginActiveIDs(t, third); len(ids) != 0 {
		t.Fatalf("the third open rearmed the task: %v", ids)
	}
	if third.controller.resolveCount() != 0 {
		t.Fatal("the third open resolved an Agent")
	}
}

func TestPluginKeepsAnActiveTaskAfterAFailedDelivery(t *testing.T) {
	for _, failure := range []string{"flush", "write"} {
		t.Run(failure, func(t *testing.T) {
			trap := &writeTrap{}
			h, err := tryBootWith(t, bootOptions{
				root: t.TempDir(), withController: true, everySessionStored: true, hooks: trap.hooks(),
			})
			if err != nil {
				t.Fatal(err)
			}
			sessionID := "failed-delivery"
			agent := agentFor(t, h.ctx, sessionID, nil)
			registerAgent(t, h.ctx, agent)
			h.controller.setAgent(sessionID, agent)
			record := pluginCreate(t, h, "Keep pending", `{"kind":"after","after_seconds":1}`,
				pluginSessionTarget(sessionID), pluginActor(sessionID))
			before := h.changeCount()
			if failure == "flush" {
				h.pushFlushHook(func(*session.Session) error { return errors.New("flush failed") })
			} else {
				trap.arm()
			}
			h.advance(t, 1000)
			if got := agent.followupCount(); got != 1 {
				t.Fatalf("delivered %d reminders", got)
			}
			if got := h.flushCount(); got != 1 {
				t.Fatalf("flushed %d times", got)
			}
			if got := h.changeCount() - before; got != 0 {
				t.Fatalf("a failed delivery announced %d changes", got)
			}
			entries, err := h.service.CatalogChecked()
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].ID != record.ID || entries[0].Status != StatusActive || entries[0].LastDelivery != nil {
				t.Fatalf("unexpected catalog: %+v", entries)
			}
			if ids := pluginActiveIDs(t, h); !reflect.DeepEqual(ids, []string{record.ID}) {
				t.Fatalf("the failed task changed: %v", ids)
			}
			stored := pluginStoredTask(t, h, record.ID)
			if expected := pluginCreatedValue(record, sessionID); !reflect.DeepEqual(stored, expected) {
				t.Fatalf("stored value\n got %+v\nwant %+v", stored, expected)
			}
			h.advance(t, 86_400_000)
			if got := agent.followupCount(); got != 1 {
				t.Fatalf("retried %d times", got-1)
			}
		})
	}
}

// --- Schedule activation and shutdown ---

func TestPluginReadsPreExistingBindingsAndRetainsReceipts(t *testing.T) {
	sessionID := "restored"
	pending, err := CreateAfterScheduleRecord("persisted", "Restored", 1, mustMillis(t, pluginClockStart), "Restored")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	h, err := tryBootLifecycle(t, root, nil, []ScheduleTask{boundValue(t, sessionID, pending)}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return storedSessionOf(id, nil), nil
	})
	agent := agentFor(t, h.ctx, sessionID, nil)
	registerAgent(t, h.ctx, agent)
	h.controller.setAgent(sessionID, agent)
	recurring := pluginCreate(t, h, "Recurring", `{"kind":"every","every_seconds":300}`,
		pluginSessionTarget(sessionID), pluginActor(sessionID))
	before := h.changeCount()
	// DSH's fake timers fire each due timer at its own instant, so the seeded
	// one-shot delivers at 00:00:01 and the recurring one at 00:05:00; two
	// advances reproduce that with one wall-clock jump per delivery.
	h.advance(t, 1000)
	h.advance(t, 299_000)
	if got := agent.followupCount(); got != 2 {
		t.Fatalf("delivered %d reminders", got)
	}
	followups := agent.followupMessages()
	ids := pluginActiveIDs(t, h)
	if len(ids) != 1 || ids[0] != recurring.ID {
		t.Fatalf("unexpected remaining tasks: %v", ids)
	}
	entries, err := h.service.CatalogChecked()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ScheduleCatalogEntry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	restoredEntry, ok := byID["persisted"]
	if !ok || restoredEntry.Status != StatusEnded || restoredEntry.LastDelivery == nil ||
		restoredEntry.LastDelivery.ScheduledAt != pending.ScheduledAt ||
		restoredEntry.LastDelivery.DeliveredAt != "2026-09-16T00:00:01.000Z" ||
		restoredEntry.LastDelivery.MessageID != string(followups[0].ID) ||
		restoredEntry.LastDelivery.TargetSessionID != sessionID {
		t.Fatalf("unexpected restored entry: %+v", restoredEntry)
	}
	remaining, ok := byID[recurring.ID]
	if !ok || remaining.Status != StatusActive || remaining.ScheduledAt != "2026-09-16T00:10:00.000Z" ||
		remaining.LastDelivery == nil ||
		remaining.LastDelivery.ScheduledAt != "2026-09-16T00:05:00.000Z" ||
		remaining.LastDelivery.DeliveredAt != "2026-09-16T00:05:00.000Z" ||
		remaining.LastDelivery.MessageID != string(followups[1].ID) ||
		remaining.LastDelivery.TargetSessionID != sessionID {
		t.Fatalf("unexpected recurring entry: %+v", remaining)
	}
	// Each delivery announces its receipt write and then the end of the target
	// Agent's execution.
	if got := h.changeCount() - before; got != 4 {
		t.Fatalf("unexpected change count %d", got)
	}
}

func TestPluginRejectsAPersistedTaskWhoseKeyDisagrees(t *testing.T) {
	root := t.TempDir()
	_, err := tryBootWith(t, bootOptions{
		root: root, withController: true, everySessionStored: true, asRow: true,
		extra: func(_ *scheduleHarness, ctx cordis.Context) error {
			return seedMismatchedTask(t, ctx)
		},
	})
	if err == nil || !strings.Contains(err.Error(), "differs from record id") {
		t.Fatalf("unexpected activation result: %v", err)
	}
}

// DSH's second mismatch case replaces `facility.open` with a domain whose
// `close` rejects and asserts the mismatch diagnostic and its warning survive.
// Go's `*storagedomain.Domain.Close` ignores the backend unit's close error
// and always answers nil, so neither the rejection nor the warning is
// constructible here (PARITY deviation).

// seedMismatchedTask stores one row under a key that differs from its record
// identity, before the service opens its domain.
func seedMismatchedTask(t *testing.T, ctx cordis.Context) error {
	t.Helper()
	facility, ok := cordis.Get(ctx, storagedomain.Key)
	if !ok || facility == nil {
		t.Fatal("storage domain missing")
	}
	domain, err := facility.Open(ScheduleDomain)
	if err != nil {
		return err
	}
	table, err := domain.Table("tasks")
	if err != nil {
		_ = domain.Close()
		return err
	}
	record, err := CreateAfterScheduleRecord("actual", "Mismatch", 60, mustMillis(t, pluginClockStart), "Mismatch")
	if err != nil {
		_ = domain.Close()
		return err
	}
	task := taskValue(t, record, ScheduleTarget{Kind: TargetSession, SessionID: "bound"}, nil)
	if err := table.Put("different", task); err != nil {
		_ = domain.Close()
		return err
	}
	return domain.Close()
}

func TestPluginRejectsAMissingCreationSelector(t *testing.T) {
	h := pluginBoot(t, true)
	_, err := h.service.Create(ScheduleCreateRequest{
		Title: "Missing schedule", Prompt: "Missing schedule", Timing: timingFromJSON(t, `{"kind":"invalid"}`),
		Target: pluginSessionTarget("caller"),
	}, pluginActor("caller"))
	input, ok := err.(*ScheduleInputError)
	if !ok || input.Code != CodeInvalidRule ||
		input.Message != "timing must contain exactly kind and its matching selector." {
		t.Fatalf("unexpected failure: %v", err)
	}
	_, err = h.service.Create(ScheduleCreateRequest{
		Title: "Conflicting selectors", Prompt: "Conflicting selectors",
		Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60,"at":"2026-09-16T00:01:00.000Z"}`),
		Target: pluginSessionTarget("caller"),
	}, pluginActor("caller"))
	input, ok = err.(*ScheduleInputError)
	if !ok || input.Code != CodeInvalidRule ||
		input.Message != "timing must contain exactly kind and its matching selector." {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestPluginKeepsHistoricalSessionEventsInert(t *testing.T) {
	h := pluginBoot(t, true)
	record, err := CreateAfterScheduleRecord("historical", "Old task", 60, mustMillis(t, pluginClockStart), "Old task")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := cordis.Get(h.ctx, session.Key)
	creation := session.SessionEvent{
		Type: "schedule/change", Seq: 0, Time: mustMillis(t, pluginClockStart),
		Data: json.RawMessage(`{"version":1,"operation":"create","schedule":` + pluginRaw(t, record) + `}`),
	}
	created, err := store.Create(h.ctx, session.SessionID("historical-session"),
		&session.CreateSessionOptions{Seed: []session.SessionEvent{creation}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range created.SnapshotEvents(0, -1) {
		if event.Type == "schedule/change" {
			found = true
		}
	}
	if !found {
		t.Fatal("the seeded event is missing")
	}
	if ids := pluginActiveIDs(t, h); len(ids) != 0 {
		t.Fatalf("a historical event armed a task: %v", ids)
	}
	if h.controller.resolveCount() != 0 {
		t.Fatal("a historical event resolved an Agent")
	}
	if warnings := h.warnings(); len(warnings) != 0 {
		t.Fatalf("a historical event warned: %v", warnings)
	}
}

// captureSlog records the kernel's own diagnostics: dispatch-boundary panic
// containment is reported through `log/slog`, not through the Cordis logger.
type captureSlog struct {
	mu      sync.Mutex
	records []slogRecord
}

// slogRecord is one captured attribute-bearing message.
type slogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// Enabled implements slog.Handler.
func (*captureSlog) Enabled(context.Context, slog.Level) bool { return true }

// Handle implements slog.Handler.
func (h *captureSlog) Handle(_ context.Context, record slog.Record) error {
	attrs := map[string]string{}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, slogRecord{level: record.Level, msg: record.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

// WithAttrs implements slog.Handler.
func (h *captureSlog) WithAttrs([]slog.Attr) slog.Handler { return h }

// WithGroup implements slog.Handler.
func (h *captureSlog) WithGroup(string) slog.Handler { return h }

// captured lists the recorded messages.
func (h *captureSlog) captured() []slogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]slogRecord{}, h.records...)
}

// installSlog captures the kernel's own diagnostics for the rest of the test.
func installSlog(t *testing.T) *captureSlog {
	t.Helper()
	capture := &captureSlog{}
	previous := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return capture
}

// pluginRaw encodes one record as JSON.
func pluginRaw(t *testing.T, record ScheduleRecord) string {
	t.Helper()
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// --- tool surface ---

// toolSurface mounts the production tool runtime over the harness (DSH's
// harness mounts SystemPrompt, ToolRuntime and the native registry).
func toolSurface(t *testing.T, h *scheduleHarness) *tools.ToolsService {
	t.Helper()
	for _, plugin := range []cordis.Plugin{&systemprompt.Plugin{}, &tools.Plugin{}, toolregistrynative.Plugin{}} {
		if _, err := h.ctx.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	service, ok := cordis.Get(h.ctx, tools.Key)
	if !ok || service == nil {
		t.Fatal("tools service missing")
	}
	return service
}

func TestPluginRegistersNoToolsForRootsOrOwnedChildren(t *testing.T) {
	h := pluginBoot(t, true)
	// The existing root is entered before the tool surface and the service
	// start (DSH `beforeService`).
	parent := agentFor(t, h.ctx, "existing-root", nil)
	enterAgent(t, h.ctx, parent)
	ctx := h.ctx
	toolsService := toolSurface(t, h)
	child := agentFor(t, ctx, "owned-child", nil)
	enterAgent(t, ctx, child)
	registry, _ := cordis.Get(ctx, coreagent.Key)
	if listed := registry.List(); len(listed) != 2 {
		t.Fatalf("unexpected Agents: %v", listed)
	}
	for _, name := range []string{"schedule_create", "schedule_list", "schedule_view", "schedule_edit"} {
		for _, scope := range []any{nil, parent, child} {
			if definition, err := toolsService.Get(name, scope); err != nil || definition != nil {
				t.Fatalf("%s is registered for %v: %+v %v", name, scope, definition, err)
			}
		}
	}
}

func TestPluginRegistersNoToolsForANewRootAndRejectsManagementAfterTeardown(t *testing.T) {
	h := bootLifecycle(t, t.TempDir(), nil, nil, true)
	toolsService := toolSurface(t, h)
	agent := agentFor(t, h.ctx, "new-root", nil)
	registerAgent(t, h.ctx, agent)
	if definition, err := toolsService.Get("schedule_create", agent); err != nil || definition != nil {
		t.Fatalf("schedule_create is registered: %+v %v", definition, err)
	}
	service := h.service
	h.disposeService(t)
	if _, err := service.Edit(ScheduleEditRequest{ID: "gone", Action: EditDelete}, nil); err == nil ||
		!strings.Contains(err.Error(), "Schedule service is stopping") {
		t.Fatalf("unexpected failure: %v", err)
	}
}
