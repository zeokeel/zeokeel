// Port of the management surface of DSH packages/schedule/schedule/tests/
// management.spec.ts and tests/domain-restart.spec.ts that needs no live
// Agent, plus tests/time-source.spec.ts.

package schedule

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// createAfter creates one `after` task through the service.
func createAfter(t *testing.T, h *scheduleHarness, title string, seconds float64, target *ScheduleTargetRequest) ScheduleCatalogEntry {
	t.Helper()
	entry, err := h.service.Create(ScheduleCreateRequest{
		Title: title, Prompt: title, Timing: timingFromJSON(t, `{"kind":"after","after_seconds":`+jsNumber(seconds)+`}`),
		Target: target,
	}, nil)
	if err != nil {
		t.Fatalf("create %q: %v", title, err)
	}
	return entry
}

func TestCreateStoresAnActiveTaskWithItsInvolvedSessions(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	harness.addStoredSession("owner")
	entry := createAfter(t, harness, "Reminder", 60,
		&ScheduleTargetRequest{Kind: TargetSession, SessionID: "owner"})
	if entry.Kind != KindAfter || entry.Status != StatusActive || entry.Title != "Reminder" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if entry.CreatedAt != "2026-09-16T00:00:00.000Z" || entry.UpdatedAt != entry.CreatedAt {
		t.Fatalf("unexpected timestamps: %+v", entry)
	}
	if len(entry.InvolvedSessionIDs) != 1 || entry.InvolvedSessionIDs[0] != "owner" {
		t.Fatalf("unexpected involved sessions: %+v", entry.InvolvedSessionIDs)
	}
	if entry.Target.Kind != TargetSession || entry.Target.SessionID != "owner" {
		t.Fatalf("unexpected target: %+v", entry.Target)
	}
	if entry.AfterSeconds == nil || *entry.AfterSeconds != 60 {
		t.Fatalf("unexpected delay: %+v", entry.AfterSeconds)
	}
	if entry.ScheduledAt != "2026-09-16T00:01:00.000Z" {
		t.Fatalf("unexpected target instant %q", entry.ScheduledAt)
	}
	if harness.changeCount() == 0 {
		t.Fatal("a committed create announces schedule/changed")
	}

	// A `new` target involves no Session.
	detached := createAfter(t, harness, "Report", 60, &ScheduleTargetRequest{Kind: TargetNew})
	if len(detached.InvolvedSessionIDs) != 0 || detached.Target.Kind != TargetNew ||
		detached.Target.Create == nil {
		t.Fatalf("unexpected detached entry: %+v", detached)
	}

	// The default destination creates one Session at first delivery.
	defaulted := createAfter(t, harness, "Follow-up", 60, nil)
	if defaulted.Target.Kind != TargetNewOnce || defaulted.Target.SessionID == "" ||
		len(defaulted.InvolvedSessionIDs) != 1 || defaulted.InvolvedSessionIDs[0] != defaulted.Target.SessionID {
		t.Fatalf("unexpected default destination: %+v", defaulted)
	}
}

func TestCreateRefusesAnUnknownTargetSession(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	_, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Reminder", Prompt: "Reminder",
		Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60}`),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: "missing"},
	}, nil)
	input, ok := err.(*ScheduleInputError)
	if !ok || input.Code != CodeInvalidRule {
		t.Fatalf("unexpected failure: %v", err)
	}
	// The Remote form preserves the input code.
	remote := remoteScheduleInput(err)
	remoteErr := asRemoteErrorForTest(remote)
	if remoteErr == nil || remoteErr.Code != RemoteErrorInputInvalid {
		t.Fatalf("unexpected Remote failure: %v", remote)
	}
	if details, _ := remoteErr.Details["code"].(string); details != CodeInvalidRule {
		t.Fatalf("unexpected Remote details: %v", remoteErr.Details)
	}
}

func TestCreateRefusesAnEmptyCreateSpecValue(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	_, err := harness.service.Create(ScheduleCreateRequest{
		Title: "Reminder", Prompt: "Reminder",
		Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60}`),
		Target: &ScheduleTargetRequest{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{Cwd: stringPtr("")}},
	}, nil)
	if err == nil {
		t.Fatal("an empty cwd must be refused")
	}
}

func TestListOrdersAndPaginates(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	first := createAfter(t, harness, "First", 60, &ScheduleTargetRequest{Kind: TargetNew})
	harness.clock.Advance(t, 1000)
	second := createAfter(t, harness, "Second", 30, &ScheduleTargetRequest{Kind: TargetNew})
	harness.clock.Advance(t, 1000)
	third := createAfter(t, harness, "Third", 90, &ScheduleTargetRequest{Kind: TargetNew})

	page, err := harness.service.List(ScheduleListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || page.Shown != 3 || page.Limit != DefaultListLimit || page.Offset != 0 {
		t.Fatalf("unexpected page: %+v", page)
	}
	// Active tasks come first, ordered by next occurrence.
	if page.Items[0].ID != second.ID || page.Items[1].ID != first.ID || page.Items[2].ID != third.ID {
		t.Fatalf("unexpected order: %v, %v, %v", page.Items[0].ID, page.Items[1].ID, page.Items[2].ID)
	}
	limited, err := harness.service.List(ScheduleListRequest{Limit: floatPtr(2), Offset: floatPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	if limited.Shown != 2 || limited.Total != 3 || limited.Offset != 1 || limited.Items[0].ID != first.ID {
		t.Fatalf("unexpected limited page: %+v", limited)
	}
	active := true
	onlyActive, err := harness.service.List(ScheduleListRequest{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	if onlyActive.Total != 3 {
		t.Fatalf("unexpected active filter: %+v", onlyActive)
	}
	inactive := false
	onlyInactive, err := harness.service.List(ScheduleListRequest{Active: &inactive})
	if err != nil {
		t.Fatal(err)
	}
	if onlyInactive.Total != 0 {
		t.Fatalf("unexpected inactive filter: %+v", onlyInactive)
	}
	for _, limit := range []float64{0, 501, 1.5} {
		if _, err := harness.service.List(ScheduleListRequest{Limit: &limit}); err == nil {
			t.Fatalf("limit %v was accepted", limit)
		}
	}
	negative := -1.0
	if _, err := harness.service.List(ScheduleListRequest{Offset: &negative}); err == nil {
		t.Fatal("a negative offset was accepted")
	}
}

func TestViewReportsAMissAndCatalogListsEveryTask(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	created := createAfter(t, harness, "Reminder", 60, &ScheduleTargetRequest{Kind: TargetNew})
	viewed, err := harness.service.View(ScheduleViewRequest{ID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := viewed.(ScheduleCatalogEntry)
	if !ok || entry.ID != created.ID {
		t.Fatalf("unexpected view: %+v", viewed)
	}
	missing, err := harness.service.View(ScheduleViewRequest{ID: "nope"})
	if err != nil {
		t.Fatal(err)
	}
	if miss, ok := missing.(ScheduleNotFoundResult); !ok || miss.Code != CodeScheduleNotFound {
		t.Fatalf("unexpected miss: %+v", missing)
	}
	if catalog := harness.service.Catalog(); len(catalog) != 1 || catalog[0].ID != created.ID {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
}

func TestEditAppliesOneAtomicPatchAndReportsConflicts(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	created := createAfter(t, harness, "Reminder", 60, &ScheduleTargetRequest{Kind: TargetNew})
	title := "  Renamed  "
	prompt := "  New prompt  "
	updated, err := harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate, Patch: &SchedulePatch{Title: &title, Prompt: &prompt},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := updated.(ScheduleCatalogEntry)
	if entry.Title != "Renamed" || entry.Prompt != "New prompt" {
		t.Fatalf("unexpected edit: %+v", entry)
	}
	if entry.ScheduledAt != created.ScheduledAt {
		t.Fatalf("a descriptive edit keeps the target: %+v", entry)
	}
	if entry.UpdatedAt <= created.UpdatedAt {
		t.Fatalf("updatedAt must advance: %q → %q", created.UpdatedAt, entry.UpdatedAt)
	}

	// A stale revision is a non-mutating conflict.
	stale := created.UpdatedAt
	conflict, err := harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
		ExpectedUpdatedAt: OptionalString{Present: true, Value: &stale},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result, ok := conflict.(ScheduleConflictResult); !ok || result.Code != CodeScheduleConflict {
		t.Fatalf("unexpected conflict result: %+v", conflict)
	}

	// An empty patch is refused.
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: created.ID, Action: EditUpdate, Patch: &SchedulePatch{},
	}, nil); err == nil {
		t.Fatal("an empty patch was accepted")
	}

	// Deletion reports the outcome and leaves a miss behind.
	deleted, err := harness.service.Edit(ScheduleEditRequest{ID: created.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result, ok := deleted.(ScheduleDeleteResult); !ok || !result.Deleted {
		t.Fatalf("unexpected delete result: %+v", deleted)
	}
	missing, err := harness.service.Edit(ScheduleEditRequest{ID: created.ID, Action: EditDelete}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if miss, ok := missing.(ScheduleNotFoundResult); !ok || miss.Code != CodeScheduleNotFound {
		t.Fatalf("unexpected second delete: %+v", missing)
	}
}

func TestDeleteInactiveRemovesOnlyEndedTasks(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	active := createAfter(t, harness, "Active", 60, &ScheduleTargetRequest{Kind: TargetNew})
	// Seed one ended and one paused row through the store.
	ended := seededTask(t, harness, "ended-row", StatusEnded, "2026-09-16T00:05:00.000Z")
	paused := seededTask(t, harness, "paused-row", StatusPaused, "2026-09-16T00:06:00.000Z")

	result, err := harness.service.DeleteInactive()
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 1 {
		t.Fatalf("unexpected deletion count %d", result.Deleted)
	}
	if _, ok, err := harness.service.tasks.Get(ended); err != nil || ok {
		t.Fatal("the ended row must be gone")
	}
	for _, id := range []string{active.ID, paused} {
		if _, ok, _ := harness.service.tasks.Get(id); !ok {
			t.Fatalf("row %q must remain", id)
		}
	}
	// A second call removes nothing.
	again, err := harness.service.DeleteInactive()
	if err != nil {
		t.Fatal(err)
	}
	if again.Deleted != 0 {
		t.Fatalf("unexpected second count %d", again.Deleted)
	}
}

// seededTask writes one stored row and answers its identity.
func seededTask(t *testing.T, h *scheduleHarness, id, status, scheduledAt string) string {
	t.Helper()
	record, err := CreateAtScheduleRecord(id, "Seeded", mustAt(t, scheduledAt),
		mustMillis(t, "2026-09-16T00:00:00.000Z"), "Seeded")
	if err != nil {
		t.Fatal(err)
	}
	task := ScheduleTask{
		Record: record, Target: ScheduleTarget{Kind: TargetNew, Create: &ScheduleSessionCreateSpec{}},
		InvolvedSessionIDs: []string{}, Status: status,
		CreatedAt: "2026-09-16T00:00:00.000Z", UpdatedAt: "2026-09-16T00:00:00.000Z",
		DeliveryHistory: ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{}},
	}
	if err := h.service.tasks.Put(id, task); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHistoryRejectsAnInvalidLimit(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	created := createAfter(t, harness, "Reminder", 60, &ScheduleTargetRequest{Kind: TargetNew})
	for _, limit := range []float64{0, -1, 101, 1.5} {
		_, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: created.ID, Limit: limit})
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeInvalidRule {
			t.Fatalf("limit %v: unexpected failure %v", limit, err)
		}
	}
	page, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: created.ID, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	history, ok := page.(ScheduleDeliveryHistoryPage)
	if !ok || len(history.Records) != 0 || history.Retention.Days != 30 || history.Retention.Records != 200 {
		t.Fatalf("unexpected history: %+v", page)
	}
	miss, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: "missing", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result, ok := miss.(ScheduleDeliveryHistoryMiss); !ok || result.Code != CodeScheduleNotFound {
		t.Fatalf("unexpected history miss: %+v", miss)
	}
}

func TestDeliveryLimitsReportsTheConfiguredSpacing(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	if limits := harness.service.DeliveryLimits(); limits.NewSessionIntervalSeconds != DefaultNewSessionIntervalSeconds {
		t.Fatalf("unexpected default limits: %+v", limits)
	}
	configured := boot(t, t.TempDir(), &Config{
		DeliveryHistoryDays: floatPtr(7), DeliveryHistoryRecords: floatPtr(9), NewSessionIntervalSeconds: floatPtr(300),
	})
	if limits := configured.service.DeliveryLimits(); limits.NewSessionIntervalSeconds != 300 {
		t.Fatalf("unexpected configured limits: %+v", limits)
	}
	if configured.service.limits.Retention.Days != 7 || configured.service.limits.Retention.Records != 9 {
		t.Fatalf("unexpected configured retention: %+v", configured.service.limits.Retention)
	}
}

func TestRunReportsMissesAndSourceDeliveryBounds(t *testing.T) {
	harness := boot(t, t.TempDir(), nil)
	created := createAfter(t, harness, "Reminder", 60, &ScheduleTargetRequest{Kind: TargetNew})
	if _, err := harness.service.Run(ScheduleRunRequest{ID: "missing"}); err != nil {
		t.Fatal(err)
	} else {
		result, err := harness.service.Run(ScheduleRunRequest{ID: "missing"})
		if err != nil {
			t.Fatal(err)
		}
		if miss, ok := result.(ScheduleNotFoundResult); !ok || miss.Code != CodeScheduleNotFound {
			t.Fatalf("unexpected run miss: %+v", result)
		}
	}
	// An oversized observation is refused before any delivery.
	oversized := AutomationCandidate{Text: string(make([]rune, maxSourceJSONBytes))}
	err := harness.service.Submit(created.ID, oversized)
	source, ok := err.(*SourceError)
	if !ok || source.Code != SourceInputTooLarge {
		t.Fatalf("unexpected source failure: %v", err)
	}
	// A source observation for a missing task names the task.
	err = harness.service.Submit("missing", AutomationCandidate{Text: "x"})
	source, ok = err.(*SourceError)
	if !ok || source.Code != SourceTaskUnavailable {
		t.Fatalf("unexpected source failure: %v", err)
	}
}

// TimeSource (tests/time-source.spec.ts).

func TestTimeSourceNotifiesWithoutATimestamp(t *testing.T) {
	var calls atomic.Int64
	source := NewTimeSource(nil, func() error { calls.Add(1); return nil }, func(error) {})
	source.Request()
	waitFor(t, func() bool { return calls.Load() == 1 })
	if err := source.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestTimeSourceReplacesOrCancelsItsOneArmedTimer(t *testing.T) {
	clock := &fakeClock{now: mustMillis(t, "2026-09-16T00:00:00.000Z")}
	var calls atomic.Int64
	source := NewTimeSource(clock, func() error { calls.Add(1); return nil }, func(error) {})
	source.Arm(intPtr(clock.Now() + 10))
	source.Arm(intPtr(clock.Now() + 20))
	if got := clock.timerCount(); got != 1 {
		t.Fatalf("want one armed timer, got %d", got)
	}
	clock.Advance(t, 10)
	if calls.Load() != 0 {
		t.Fatal("the replaced timer must not fire")
	}
	source.Arm(nil)
	if got := clock.timerCount(); got != 0 {
		t.Fatalf("want no armed timer, got %d", got)
	}
	clock.Advance(t, 10)
	if calls.Load() != 0 {
		t.Fatal("a cancelled timer must not fire")
	}
	source.Arm(intPtr(clock.Now() + 5))
	clock.Advance(t, 1)
	if calls.Load() != 0 {
		t.Fatal("the timer must not fire early")
	}
	clock.Advance(t, 4)
	waitFor(t, func() bool { return calls.Load() == 1 })
	if got := clock.timerCount(); got != 0 {
		t.Fatalf("a fired timer is no longer armed: %d", got)
	}
	if err := source.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestTimeSourceSignalsEachLongWaitSegment(t *testing.T) {
	start := mustMillis(t, "2026-09-16T00:00:00.000Z")
	clock := &fakeClock{now: start}
	deadline := start + MaxTimerDelayMs + 2000
	var received signalRecorder
	var source *TimeSource
	source = NewTimeSource(clock, func() error {
		now := clock.Now()
		received.add(now)
		if now < deadline {
			source.Arm(intPtr(deadline))
		} else {
			source.Arm(nil)
		}
		return nil
	}, func(error) {})
	source.Arm(intPtr(deadline))
	clock.Advance(t, MaxTimerDelayMs)
	waitFor(t, func() bool { return len(received.snapshot()) == 1 })
	if got := received.snapshot()[0]; got != start+MaxTimerDelayMs {
		t.Fatalf("unexpected first signal %d", got)
	}
	if got := clock.timerCount(); got != 1 {
		t.Fatalf("want one re-armed timer, got %d", got)
	}
	// A clock rollback moves the deadline sooner.
	clock.Set(start + MaxTimerDelayMs - 1000)
	clock.Advance(t, 2000)
	waitFor(t, func() bool { return len(received.snapshot()) == 2 })
	if got := received.snapshot()[1]; got != deadline-1000 {
		t.Fatalf("unexpected second signal %d", got)
	}
	clock.Advance(t, 1000)
	waitFor(t, func() bool { return len(received.snapshot()) == 3 })
	if got := received.snapshot()[2]; got != deadline {
		t.Fatalf("unexpected third signal %d", got)
	}
	if got := clock.timerCount(); got != 0 {
		t.Fatalf("want no armed timer, got %d", got)
	}
	if err := source.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// signalRecorder collects the time signals of a concurrent callback.
type signalRecorder struct {
	mu     sync.Mutex
	values []int64
}

// add records one signal.
func (r *signalRecorder) add(value int64) {
	r.mu.Lock()
	r.values = append(r.values, value)
	r.mu.Unlock()
}

// snapshot copies the recorded signals.
func (r *signalRecorder) snapshot() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.values...)
}

// floatPtr takes the address of a float.
func floatPtr(value float64) *float64 { return &value }

// stringPtr takes the address of a string.
func stringPtr(value string) *string { return &value }

// intPtr takes the address of an int64.
func intPtr(value int64) *int64 { return &value }

// asRemoteErrorForTest exposes the Remote failure carried by an error.
func asRemoteErrorForTest(err error) *remoteErrorView {
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		return nil
	}
	return &remoteErrorView{Code: remote.Code, Details: remote.Details}
}

// remoteErrorView is the fields a test asserts on one Remote failure.
type remoteErrorView struct {
	Code    string
	Details map[string]any
}
