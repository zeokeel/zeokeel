// Port of DSH packages/schedule/schedule/tests/delete-inactive.spec.ts.
//
// Host-wide removal of every ended task shares per-row deletion's durability
// rules.

package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// endedRowValue builds one ended task carrying one saved delivery (DSH
// `endedRow`).
func endedRowValue(t *testing.T, sessionID, id, title string) ScheduleTask {
	t.Helper()
	receipt := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-15T23:59:00.000Z", DeliveredAt: "2026-09-15T23:59:01.000Z",
		MessageID: id + "-delivery", TargetSessionID: sessionID,
	}
	record, err := CreateAfterScheduleRecord(id, title, 60, mustMillis(t, "2026-09-16T00:00:00.000Z"), title)
	if err != nil {
		t.Fatal(err)
	}
	return ScheduleTask{
		Record: record, Target: ScheduleTarget{Kind: TargetSession, SessionID: sessionID},
		InvolvedSessionIDs: []string{sessionID}, Status: StatusEnded,
		CreatedAt: seedTime, UpdatedAt: seedTime,
		LastDelivery:    &receipt,
		DeliveryHistory: ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{{ScheduleDeliveryReceipt: receipt}}},
	}
}

// armedRowValue builds one active task (DSH `createAfterScheduleRecord` +
// status active).
func armedRowValue(t *testing.T, sessionID, id, title string, status string) ScheduleTask {
	t.Helper()
	record, err := CreateAfterScheduleRecord(id, title, 3600, mustMillis(t, "2026-09-16T00:00:00.000Z"), title)
	if err != nil {
		t.Fatal(err)
	}
	return ScheduleTask{
		Record: record, Target: ScheduleTarget{Kind: TargetSession, SessionID: sessionID},
		InvolvedSessionIDs: []string{sessionID}, Status: status,
		CreatedAt: seedTime, UpdatedAt: seedTime,
		DeliveryHistory: ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{}},
	}
}

// catalogTitles lists the sorted titles of the current catalog.
func catalogTitles(entries []ScheduleCatalogEntry) []string {
	titles := make([]string, 0, len(entries))
	for _, entry := range entries {
		titles = append(titles, entry.Title)
	}
	sort.Strings(titles)
	return titles
}

func TestDeleteInactiveRemovesEndedTasksAcrossSessions(t *testing.T) {
	seeded := []ScheduleTask{
		endedRowValue(t, "ended-first", "ended-a", "Ended first"),
		endedRowValue(t, "ended-second", "ended-b", "Ended second"),
		armedRowValue(t, "still-armed", "paused", "Paused", StatusPaused),
		armedRowValue(t, "still-armed", "armed", "Still armed", StatusActive),
	}
	harness := bootSeeded(t, t.TempDir(), nil, seeded)
	result, err := harness.service.DeleteInactive()
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 2 {
		t.Fatalf("deleted %d", result.Deleted)
	}
	if titles := catalogTitles(harness.service.Catalog()); len(titles) != 2 ||
		titles[0] != "Paused" || titles[1] != "Still armed" {
		t.Fatalf("unexpected catalog %+v", titles)
	}
	inactive := false
	listed, err := harness.service.List(ScheduleListRequest{Active: &inactive})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != "paused" {
		t.Fatalf("unexpected inactive page %+v", listed.Items)
	}
	// The saved delivery records went with their rows, so history no longer
	// resolves them.
	for _, id := range []string{"ended-a", "ended-b"} {
		history, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: id, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		miss, ok := history.(ScheduleDeliveryHistoryMiss)
		if !ok || miss.ID != id || miss.Code != CodeScheduleNotFound {
			t.Fatalf("unexpected history for %q: %+v", id, history)
		}
	}
	if count := harness.changeCount(); count != 1 {
		t.Fatalf("change notifications %d", count)
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatalf("resolutions %d", harness.controller.resolveCount())
	}
}

func TestDeleteInactiveReportsZeroWithoutAnnouncing(t *testing.T) {
	harness := bootSeeded(t, t.TempDir(), nil, []ScheduleTask{
		armedRowValue(t, "only-active", "armed", "Still armed", StatusActive),
	})
	result, err := harness.service.DeleteInactive()
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 0 {
		t.Fatalf("deleted %d", result.Deleted)
	}
	if count := harness.changeCount(); count != 0 {
		t.Fatalf("change notifications %d", count)
	}
	if entries := harness.service.Catalog(); len(entries) != 1 {
		t.Fatalf("catalog %d", len(entries))
	}
}

func TestDeleteInactiveClearsALargeEndedSetInOneBatch(t *testing.T) {
	// DSH uses 5000 + 5000 rows; the JSON backend rewrites the whole unit per
	// row write, so the Go case keeps the same single-batch invariant at a
	// scale that finishes quickly.
	const endedCount = 300
	const activeCount = 300
	root := t.TempDir()
	// Seed the unit document in one write: the JSON backend rewrites the whole
	// unit per row, so per-row seeding would be quadratic.
	rows := map[string]any{}
	for index := 0; index < endedCount; index++ {
		id := fmt.Sprintf("ended-%d", index)
		rows[id] = endedRowValue(t, fmt.Sprintf("ended-session-%d", index), id, fmt.Sprintf("Ended %d", index))
	}
	for index := 0; index < activeCount; index++ {
		id := fmt.Sprintf("active-%d", index)
		record, err := CreateEveryScheduleRecord(id, fmt.Sprintf("Active %d", index), 3600,
			mustMillis(t, "2026-09-16T00:00:00.000Z"), fmt.Sprintf("Active %d", index))
		if err != nil {
			t.Fatal(err)
		}
		rows[id] = ScheduleTask{
			Record: record, Target: ScheduleTarget{Kind: TargetSession, SessionID: fmt.Sprintf("active-session-%d", index)},
			InvolvedSessionIDs: []string{fmt.Sprintf("active-session-%d", index)}, Status: StatusActive,
			CreatedAt: seedTime, UpdatedAt: seedTime,
			DeliveryHistory: ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{}},
		}
	}
	document := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 2},
		"global": nil,
		"tables": map[string]any{"tasks": rows},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "schedule.json")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	batches := [][]string{}
	hooks := &gateHooks{deleteRecords: func(table string, keys []string) error {
		if table != "tasks" {
			return nil
		}
		batches = append(batches, append([]string{}, keys...))
		return nil
	}}
	harness, err := tryBootGate(t, root, nil, nil, true, hooks)
	if err != nil {
		t.Fatal(err)
	}
	result, err := harness.service.DeleteInactive()
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != endedCount {
		t.Fatalf("deleted %d", result.Deleted)
	}
	if len(batches) != 1 {
		t.Fatalf("batches %d", len(batches))
	}
	if len(batches[0]) != endedCount {
		t.Fatalf("first batch %d keys", len(batches[0]))
	}
	if count := harness.changeCount(); count != 1 {
		t.Fatalf("change notifications %d", count)
	}
	entries := harness.service.Catalog()
	if len(entries) != activeCount {
		t.Fatalf("catalog %d", len(entries))
	}
	for _, entry := range entries {
		if entry.Status != StatusActive {
			t.Fatalf("unexpected status %q", entry.Status)
		}
	}

	// Repeated cleanups reseed a small ended set through the live domain table,
	// so each round exercises the same single-batch path.
	// DSH reseeds 100 rows over 24 rounds; the JSON backend rewrites the whole
	// unit per row write, so the Go case keeps the same batch invariant with
	// fewer rounds.
	const reseeded = 20
	const rounds = 6
	for round := 0; round < rounds; round++ {
		for index := 0; index < reseeded; index++ {
			id := fmt.Sprintf("again-%d-%d", round, index)
			row := endedRowValue(t, fmt.Sprintf("again-session-%d-%d", round, index), id,
				fmt.Sprintf("Again %d-%d", round, index))
			if err := harness.service.tasks.Put(id, row); err != nil {
				t.Fatal(err)
			}
		}
		cleaned, err := harness.service.DeleteInactive()
		if err != nil {
			t.Fatal(err)
		}
		if cleaned.Deleted != reseeded {
			t.Fatalf("round %d deleted %d", round, cleaned.Deleted)
		}
		if entries := harness.service.Catalog(); len(entries) != activeCount {
			t.Fatalf("round %d catalog %d", round, len(entries))
		}
	}
	if len(batches) != rounds+1 {
		t.Fatalf("batches %d", len(batches))
	}
	for index, keys := range batches {
		want := reseeded
		if index == 0 {
			want = endedCount
		}
		if len(keys) != want {
			t.Fatalf("batch %d has %d keys, want %d", index, len(keys), want)
		}
	}
	if count := harness.changeCount(); count != rounds+1 {
		t.Fatalf("change notifications %d", count)
	}
}

func TestDeleteInactiveReportsTheBatchFailure(t *testing.T) {
	batches := [][]string{}
	hooks := &gateHooks{deleteRecords: func(table string, keys []string) error {
		if table != "tasks" {
			return nil
		}
		batches = append(batches, append([]string{}, keys...))
		return errors.New("injected batch failure")
	}}
	root := t.TempDir()
	harness, err := tryBootGate(t, root, nil, []ScheduleTask{
		endedRowValue(t, "partial-a", "ended-a", "Partial first"),
		endedRowValue(t, "partial-b", "ended-b", "Partial second"),
	}, true, hooks)
	if err != nil {
		t.Fatal(err)
	}
	failure := func() error {
		_, err := harness.service.DeleteInactive()
		return err
	}()
	if failure == nil || !strings.Contains(failure.Error(), "injected batch failure") {
		t.Fatalf("unexpected failure %v", failure)
	}
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Fatalf("batches %+v", batches)
	}
	// One write carried both rows; the rejection may have landed some of them,
	// so observers are told to re-read even though both rows remain.
	if count := harness.changeCount(); count != 1 {
		t.Fatalf("change notifications %d", count)
	}
	titles := catalogTitles(harness.service.Catalog())
	if len(titles) != 2 || titles[0] != "Partial first" || titles[1] != "Partial second" {
		t.Fatalf("unexpected catalog %+v", titles)
	}
}

func TestDeleteInactiveQuarantinesTheDomainOnUnknownState(t *testing.T) {
	batches := 0
	hooks := &gateHooks{deleteRecords: func(table string, _ []string) error {
		if table != "tasks" {
			return nil
		}
		batches++
		return storage.NewStorageError(storage.CodeUnknownState, "injected unknown-state", nil)
	}}
	root := t.TempDir()
	harness, err := tryBootGate(t, root, nil, []ScheduleTask{
		endedRowValue(t, "quarantine-a", "ended-a", "Quarantine first"),
		endedRowValue(t, "quarantine-b", "ended-b", "Quarantine second"),
	}, true, hooks)
	if err != nil {
		t.Fatal(err)
	}
	_, failure := harness.service.DeleteInactive()
	if !storage.IsCode(failure, storage.CodeUnknownState) {
		t.Fatalf("unexpected failure %v", failure)
	}
	if batches != 1 {
		t.Fatalf("batches %d", batches)
	}
	if count := harness.changeCount(); count != 1 {
		t.Fatalf("change notifications %d", count)
	}
	// The quarantined domain rejects reads instead of serving stale rows.
	if _, err := harness.service.tasks.Entries(); !storage.IsCode(err, storage.CodeUnknownState) {
		t.Fatalf("quarantined read: %v", err)
	}
	if _, failure := harness.service.DeleteInactive(); !storage.IsCode(failure, storage.CodeUnknownState) {
		t.Fatalf("later batch: %v", failure)
	}
	if batches != 1 {
		t.Fatalf("batches %d", batches)
	}
	// The durable rows are still there; only the in-process domain is
	// quarantined.
	durable, err := os.ReadFile(filepath.Join(root, "schedule.json"))
	if err != nil {
		t.Fatal(err)
	}
	stored := decodeUnit(t, string(durable))
	if len(stored.Tables["tasks"]) != 2 {
		t.Fatalf("durable rows %d", len(stored.Tables["tasks"]))
	}
}
