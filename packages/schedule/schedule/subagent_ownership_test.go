// Port of DSH packages/schedule/schedule/tests/subagent-ownership.spec.ts,
// tests/target-recovery.spec.ts, and tests/target-restart.spec.ts.
//
// Host Schedule refuses to arm delivery for a Session a delegated child owns;
// a failed creation of a reserved Session keeps its task due and retries the
// same identity; and real JSON task files keep Host tasks of every target kind
// across Host restarts without a Session owner.

package schedule

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// errTemporaryCreate is the first creation failure of the recovery case.
var errTemporaryCreate = errors.New("temporary create failure")

const (
	childID  = "subagent-child"
	parentID = "top-level-parent"
	// subagentRRULE is the recurrence of the ownership cases.
	subagentRRULE = "DTSTART:20260917T000000Z\nRRULE:FREQ=DAILY"
)

// subagentMeta builds a delegated child's Session metadata.
func subagentMeta(depth int, parent string) *session.SessionHeaderMeta {
	return &session.SessionHeaderMeta{Origin: "subagent", ParentSession: session.SessionID(parent), DelegationDepth: &depth}
}

// registerAgent announces one structural Agent in the registry.
func registerAgent(t *testing.T, ctx cordis.Context, fixture *HarnessAgent) {
	t.Helper()
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("agent registry missing")
	}
	if _, err := registry.Register(ctx, fixture); err != nil {
		t.Fatalf("register %q: %v", fixture.ID(), err)
	}
}

// enterAgent inserts one structural Agent without announcing it.
func enterAgent(t *testing.T, ctx cordis.Context, fixture *HarnessAgent) {
	t.Helper()
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		t.Fatal("agent registry missing")
	}
	if _, err := registry.Enter(fixture); err != nil {
		t.Fatalf("enter %q: %v", fixture.ID(), err)
	}
}

// createRequest builds one `after` creation request for a Session target.
func createRequest(t *testing.T, title, targetID string) ScheduleCreateRequest {
	t.Helper()
	return ScheduleCreateRequest{
		Title: title, Prompt: "Check",
		Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60}`),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: targetID},
	}
}

// rruleTiming builds the wire timing of one RRULE selector.
func rruleTiming(t *testing.T, rrule string) ScheduleTiming {
	t.Helper()
	raw, err := json.Marshal(struct {
		Kind  string `json:"kind"`
		RRule string `json:"rrule"`
	}{Kind: "rrule", RRule: rrule})
	if err != nil {
		t.Fatal(err)
	}
	return timingFromJSON(t, string(raw))
}

// inputCode reports the ScheduleInputError code of one failure.
func inputCode(t *testing.T, err error) string {
	t.Helper()
	input, ok := err.(*ScheduleInputError)
	if !ok {
		t.Fatalf("expected a ScheduleInputError, got %v", err)
	}
	return string(input.Code)
}

// subagentSetup boots the harness with one optional pre-seeded task.
func subagentSetup(t *testing.T, task *ScheduleTask) *scheduleHarness {
	t.Helper()
	if task == nil {
		return boot(t, t.TempDir(), nil)
	}
	h, err := tryBootWithSeed(t, t.TempDir(), nil, []ScheduleTask{*task})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSubagentOwnershipRefusesALiveSubagentSessionAndStoresNothing(t *testing.T) {
	harness := subagentSetup(t, nil)
	child := agentFor(t, harness.ctx, childID, subagentMeta(1, parentID))
	registerAgent(t, harness.ctx, child)
	before := harness.changeCount()

	_, err := harness.service.Create(createRequest(t, "Check", childID), stringPtr(childID))
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	if rows := taskEntries(t, harness); len(rows) != 0 {
		t.Fatalf("stored rows: %+v", rows)
	}
	if harness.changeCount() != before {
		t.Fatal("a refused create announces no change")
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatal("a refused create resolves no Agent")
	}
}

func TestSubagentOwnershipRefusesALiveChildWithAnExplicitSubagentOrigin(t *testing.T) {
	harness := subagentSetup(t, nil)
	parent := agentFor(t, harness.ctx, parentID, nil)
	registerAgent(t, harness.ctx, parent)
	child := agentFor(t, harness.ctx, childID, subagentMeta(1, parentID))
	enterAgent(t, harness.ctx, child)

	_, err := harness.service.Create(createRequest(t, "Check", childID), stringPtr(childID))
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	if rows := taskEntries(t, harness); len(rows) != 0 {
		t.Fatalf("stored rows: %+v", rows)
	}
}

func TestSubagentOwnershipRefusesToUpdateAStoredReminderBoundToADelegatedChild(t *testing.T) {
	record, err := CreateAfterScheduleRecord("subagent-task", "Exact prompt", 60,
		mustMillis(t, "2026-09-16T00:00:00.000Z"), "Child task")
	if err != nil {
		t.Fatal(err)
	}
	task := boundValue(t, childID, record)
	harness := subagentSetup(t, &task)
	child := agentFor(t, harness.ctx, childID, subagentMeta(1, ""))
	registerAgent(t, harness.ctx, child)
	before := harness.changeCount()
	every := timingFromJSON(t, `{"kind":"every","every_seconds":600}`)

	_, err = harness.service.Edit(ScheduleEditRequest{
		ID: record.ID, Action: EditUpdate,
		Patch: &SchedulePatch{Timing: &every},
	}, nil)
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	if harness.changeCount() != before {
		t.Fatal("a refused edit announces no change")
	}
	stored, ok, err := taskTable(t, harness).Get(record.ID)
	if err != nil || !ok {
		t.Fatalf("stored row: %v %v", ok, err)
	}
	if stored.Status != task.Status || stored.LastDelivery != nil {
		t.Fatalf("stored row changed: %+v", stored)
	}
}

func TestSubagentOwnershipRefusesADelegatedChildRecordedOnlyByDepth(t *testing.T) {
	harness := subagentSetup(t, nil)
	child := agentFor(t, harness.ctx, childID, subagentMeta(1, ""))
	registerAgent(t, harness.ctx, child)

	_, err := harness.service.Create(createRequest(t, "Check", childID), stringPtr(childID))
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	if rows := taskEntries(t, harness); len(rows) != 0 {
		t.Fatalf("stored rows: %+v", rows)
	}
}

func TestSubagentOwnershipStillCreatesAReminderForATopLevelAgent(t *testing.T) {
	harness := subagentSetup(t, nil)
	owner := agentFor(t, harness.ctx, parentID, nil)
	registerAgent(t, harness.ctx, owner)

	entry, err := harness.service.Create(createRequest(t, "Check", parentID), stringPtr(parentID))
	if err != nil {
		t.Fatal(err)
	}
	if entry.Title != "Check" {
		t.Fatalf("unexpected title %q", entry.Title)
	}
	active := true
	listed, err := harness.service.List(ScheduleListRequest{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != entry.ID {
		t.Fatalf("unexpected list: %+v", listed.Items)
	}
}

func TestSubagentOwnershipStillListsAndDeletesAStoredChildReminder(t *testing.T) {
	record, err := CreateAfterScheduleRecord("legacy-subagent-task", "Exact prompt", 60,
		mustMillis(t, "2026-09-16T00:00:00.000Z"), "Legacy task")
	if err != nil {
		t.Fatal(err)
	}
	task := boundValue(t, childID, record)
	harness := subagentSetup(t, &task)
	child := agentFor(t, harness.ctx, childID, subagentMeta(1, ""))
	registerAgent(t, harness.ctx, child)

	active := true
	listed, err := harness.service.List(ScheduleListRequest{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != record.ID {
		t.Fatalf("unexpected list: %+v", listed.Items)
	}
	catalog := harness.service.Catalog()
	if len(catalog) != 1 || catalog[0].ID != record.ID {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	result, err := harness.service.Edit(ScheduleEditRequest{ID: record.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deleted, ok := result.(ScheduleDeleteResult)
	if !ok || !deleted.Deleted || deleted.ID != record.ID {
		t.Fatalf("unexpected delete result: %+v", result)
	}
	if _, ok, _ := taskTable(t, harness).Get(record.ID); ok {
		t.Fatal("the deleted row survives")
	}
}

func TestSubagentOwnershipRefusesALiveChildWithoutReadingItsHeader(t *testing.T) {
	harness := subagentSetup(t, nil)
	registerAgent(t, harness.ctx, agentFor(t, harness.ctx, childID, subagentMeta(1, "")))
	before := harness.changeCount()

	_, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Check", Prompt: "Check",
		Timing: rruleTiming(t, subagentRRULE),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: childID},
	}, nil)
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	remote, ok := remoteScheduleInput(err).(*gateway.RemoteError)
	if !ok || remote.Code != "schedule/input-invalid" {
		t.Fatalf("unexpected remote error: %+v", remote)
	}
	if details, ok := remote.Details["code"]; !ok || details != string(CodeSubagentSession) {
		t.Fatalf("unexpected details: %+v", remote.Details)
	}
	if harness.persistence.statsCount() != 0 {
		t.Fatal("a live child needs no stored header")
	}
	if rows := taskEntries(t, harness); len(rows) != 0 {
		t.Fatalf("stored rows: %+v", rows)
	}
	if harness.changeCount() != before {
		t.Fatal("a refused create announces no change")
	}
}

func TestSubagentOwnershipRefusesAStoredSessionWhoseHeaderRecordsAChild(t *testing.T) {
	harness := subagentSetup(t, nil)
	depth := 1
	harness.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return storedSessionOf(id, &depth), nil
	})

	_, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Check", Prompt: "Check",
		Timing: rruleTiming(t, subagentRRULE),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: childID},
	}, nil)
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	if calls := harness.persistence.statCalls(); len(calls) != 1 || calls[0] != childID {
		t.Fatalf("unexpected stats: %+v", calls)
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatal("a stored child is never activated")
	}
	if rows := taskEntries(t, harness); len(rows) != 0 {
		t.Fatalf("stored rows: %+v", rows)
	}
}

func TestSubagentOwnershipRefusesToRetargetToAStoredChild(t *testing.T) {
	harness := subagentSetup(t, nil)
	harness.addStoredSession(parentID)
	created, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Check", Prompt: "Check",
		Timing: rruleTiming(t, subagentRRULE),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: parentID},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, _, err := taskTable(t, harness).Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	depth := 1
	harness.persistence.setStat(func(id string) (*sessionpersistence.SessionPersistenceSnapshot, error) {
		return storedSessionOf(id, &depth), nil
	})
	before := harness.changeCount()

	_, err = harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate,
		Patch: &SchedulePatch{Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: childID}},
	}, nil)
	if code := inputCode(t, err); code != string(CodeSubagentSession) {
		t.Fatalf("unexpected code %q", code)
	}
	after, _, err := taskTable(t, harness).Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Target.SessionID != stored.Target.SessionID || after.Target.Kind != stored.Target.Kind {
		t.Fatalf("target changed: %+v", after.Target)
	}
	if harness.changeCount() != before {
		t.Fatal("a refused retarget announces no change")
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatal("a refused retarget activates no Agent")
	}
}

func TestSubagentOwnershipStillCreatesATaskForAStoredTopLevelSession(t *testing.T) {
	harness := subagentSetup(t, nil)
	harness.addStoredSession(parentID)

	created, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Check", Prompt: "Check",
		Timing: rruleTiming(t, subagentRRULE),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: parentID},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if created.Target.Kind != TargetSession || created.Target.SessionID != parentID {
		t.Fatalf("unexpected target: %+v", created.Target)
	}
	// DSH asserts the inspected identity, not a call count: the management read
	// may inspect the header once more.
	if calls := harness.persistence.statCalls(); len(calls) == 0 || calls[0] != parentID {
		t.Fatalf("unexpected stats: %+v", calls)
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatal("a stored top-level Session is never activated")
	}
}

// TestTargetRecoveryRetriesAReservedIdentityAfterAFailedCreation is DSH
// `retries a reserved new Session identity after creation fails`.
func TestTargetRecoveryRetriesAReservedIdentityAfterAFailedCreation(t *testing.T) {
	const reserved = "reserved-retry"
	harness := boot(t, t.TempDir(), nil)
	record, err := CreateRRuleScheduleRecord("retry", "Retry", "Deliver",
		"DTSTART:20260916T000001Z\nRRULE:FREQ=DAILY;COUNT=1", harness.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	tasks := []ScheduleTask{taskValue(t, record,
		ScheduleTarget{Kind: TargetNewOnce, SessionID: reserved, Create: &ScheduleSessionCreateSpec{}}, nil)}

	var mu sync.Mutex
	agents := map[string]*HarnessAgent{}
	harness.controller.setResolve(func(id string) sessioncontroller.ApiSessionAgentResult {
		mu.Lock()
		defer mu.Unlock()
		fixture, ok := agents[id]
		if !ok {
			return sessioncontroller.ApiSessionAgentResult{Error: notFoundError(id)}
		}
		return sessioncontroller.ApiSessionAgentResult{Agent: fixture}
	})
	failures := 1
	harness.controller.setCreate(func(request sessioncontroller.SessionCreateRequest) (sessioncontroller.SessionCreateValue, error) {
		if failures > 0 {
			failures--
			return sessioncontroller.SessionCreateValue{}, errTemporaryCreate
		}
		fixture := agentFor(t, harness.ctx, string(request.SessionID), nil)
		mu.Lock()
		agents[string(request.SessionID)] = fixture
		mu.Unlock()
		return sessioncontroller.SessionCreateValue{SessionID: request.SessionID}, nil
	})

	limits := ScheduleRuntimeLimits{Retention: DeliveryRetentionBounds{Days: 30, Records: 200}, NewSessionIntervalMs: 3_600_000}
	commit := func(next ScheduleTask) error {
		mu.Lock()
		defer mu.Unlock()
		tasks[0] = next
		return nil
	}
	current := func() ScheduleTask {
		mu.Lock()
		defer mu.Unlock()
		return tasks[0]
	}
	runtime := NewScheduleRuntime(harness.ctx, harness.clock, func() []ScheduleTask {
		mu.Lock()
		defer mu.Unlock()
		return append([]ScheduleTask{}, tasks...)
	},
		func(work func() error) error { return work() }, commit, func() {}, limits,
		func(id string) (coreagent.Agent, error) {
			result := harness.controller.ResolveAgent(session.SessionID(id))
			if result.Error != nil {
				return nil, result.Error
			}
			return result.Agent, nil
		},
		func() (sessionController, error) { return harness.controller, nil })
	t.Cleanup(func() { _ = runtime.Dispose() })

	runtime.RequestDrive()
	harness.clock.Advance(t, 1000)
	waitFor(t, func() bool { return harness.controller.createCount() == 1 })
	if calls := harness.controller.created(); string(calls[0].SessionID) != reserved {
		t.Fatalf("unexpected first creation: %+v", calls)
	}
	if got := current(); got.Status != StatusActive {
		t.Fatalf("a failed creation keeps the task due: %+v", got)
	}

	runtime.RequestDrive()
	harness.clock.Advance(t, 1000)
	waitFor(t, func() bool { return current().Status == StatusEnded })
	if harness.controller.createCount() != 2 {
		t.Fatalf("unexpected creation count %d", harness.controller.createCount())
	}
	if calls := harness.controller.created(); string(calls[1].SessionID) != reserved {
		t.Fatalf("unexpected second creation: %+v", calls)
	}
	if got := current(); got.Target.Kind != TargetSession || got.Target.SessionID != reserved {
		t.Fatalf("unexpected target: %+v", got.Target)
	}
}

// TestTargetRestartReopensTasksOfEveryTargetKindByteIdentical is DSH
// `reopens Host tasks of every target kind byte-identical without activating a
// Session`.
func TestTargetRestartReopensTasksOfEveryTargetKindByteIdentical(t *testing.T) {
	root := t.TempDir()
	const restartRRULE = "DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY"

	first := boot(t, root, nil)
	harness := first
	harness.addStoredSession("restart-owner")
	create := func(request ScheduleCreateRequest) ScheduleCatalogEntry {
		t.Helper()
		entry, err := harness.service.Create(request, nil)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	created := []ScheduleCatalogEntry{
		create(ScheduleCreateRequest{Title: "Existing", Prompt: "Check state",
			Timing: rruleTiming(t, restartRRULE),
			Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: "restart-owner"}}),
		create(ScheduleCreateRequest{Title: "Once", Prompt: "Check once",
			Timing: rruleTiming(t, restartRRULE),
			Target: &ScheduleTargetRequest{Kind: TargetNewOnce, Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("/work")}}}),
		create(ScheduleCreateRequest{Title: "Every run", Prompt: "Check each",
			Timing: rruleTiming(t, restartRRULE),
			Target: &ScheduleTargetRequest{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{AgentPreset: stringPtr("reviewer")}}}),
	}
	file := harness.file
	bytes := readUnit(t, file)
	rows := storedRows(t, bytes)
	if len(rows) != len(created) {
		t.Fatalf("stored rows %d != created %d", len(rows), len(created))
	}
	document := decodeUnit(t, bytes)
	if document.Unit.Name != "schedule" || document.Unit.Version != 2 {
		t.Fatalf("unexpected envelope: %+v", document.Unit)
	}
	if document.Global != nil {
		t.Fatalf("unexpected global: %v", document.Global)
	}
	if kinds := []string{created[0].Target.Kind, created[1].Target.Kind, created[2].Target.Kind}; kinds[0] != TargetSession ||
		kinds[1] != TargetNewOnce || kinds[2] != TargetNew {
		t.Fatalf("unexpected target kinds: %+v", kinds)
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}

	second := boot(t, root, nil)
	for _, entry := range created {
		view, err := second.service.View(ScheduleViewRequest{ID: entry.ID})
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if string(decoded) != string(expected) {
			t.Fatalf("view %s differs:\n%s\n%s", entry.ID, decoded, expected)
		}
	}
	listed, err := second.service.List(ScheduleListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if listed.Total != 3 {
		t.Fatalf("unexpected total %d", listed.Total)
	}
	if second.controller.resolveCount() != 0 || second.controller.createCount() != 0 || second.persistence.statsCount() != 0 {
		t.Fatal("a restart activates nothing")
	}
	if err := second.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if again := readUnit(t, file); again != bytes {
		t.Fatal("a restart rewrote the unit")
	}
}
