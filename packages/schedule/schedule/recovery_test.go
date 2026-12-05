// Port of DSH packages/schedule/schedule/tests/recovery.spec.ts.
//
// Registered Schedule startup reads real task files without hiding or
// rewriting failed records.

package schedule

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// recoveryRoot writes one whole-unit task file and answers its root and path
// (DSH `rootWith`).
func recoveryRoot(t *testing.T, bytes string) (string, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "schedule.json")
	writeUnit(t, path, bytes)
	return root, path
}

// recoveryUnit renders a version-1 unit document (DSH `encoded`).
func recoveryUnit(t *testing.T, tasks map[string]any) string {
	t.Helper()
	return v1UnitOf(t, tasks)
}

// v1UnitOf renders a version-1 unit with several rows.
func v1UnitOf(t *testing.T, tasks map[string]any) string {
	t.Helper()
	document := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 1},
		"global": nil,
		"tables": map[string]any{"tasks": tasks},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded) + "\n"
}

// oldRecoveryTask is DSH's `oldTask`.
func oldRecoveryTask() map[string]any {
	return map[string]any{
		"sessionId": "original",
		"record": map[string]any{
			"id": "a-good", "kind": "after", "title": "Old due reminder", "prompt": "Old due reminder",
			"afterSeconds": 60, "scheduledAt": "2026-09-15T23:59:59.000Z",
		},
	}
}

// repairedRecoveryTask is DSH's `repairedTask`.
func repairedRecoveryTask() map[string]any {
	return map[string]any{
		"sessionId": "original", "status": "inactive",
		"record": map[string]any{
			"id": "z-broken", "kind": "at", "title": "Retained receipt", "prompt": "Retained receipt",
			"scheduledAt": "2026-09-15T20:00:00.000Z",
		},
		"lastDelivery": map[string]any{
			"scheduledAt": "2026-09-15T20:00:00.000Z", "deliveredAt": "2026-09-15T20:00:01.000Z",
			"messageId": "original-message",
		},
	}
}

// requireBootCode requires the startup to fail with one storage or domain code.
func requireBootCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("startup was accepted; expected %q", code)
	}
	if storage.IsCode(err, storage.StorageErrorCode(code)) || storagedomain.IsCode(err, storagedomain.DomainErrorCode(code)) {
		return
	}
	t.Fatalf("unexpected startup failure for %q: %v", code, err)
}

func TestRecoveryRejectsAnInvalidStoreThenReadsItAfterRepair(t *testing.T) {
	brokenJSON := "{broken json"
	versionThree := v1UnitOf(t, map[string]any{"a-good": oldRecoveryTask(), "z-broken": repairedRecoveryTask()})
	versionThree = strings.Replace(versionThree, `"version": 1`, `"version": 3`, 1)
	invalidRow := v1UnitOf(t, map[string]any{"a-good": oldRecoveryTask(), "z-broken": map[string]any{"invalid": true}})
	cases := []struct {
		name  string
		bytes string
		code  string
	}{
		{"malformed", brokenJSON, "malformed-medium"},
		{"version", versionThree, "version-mismatch"},
		{"invalid", invalidRow, "invalid-record"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root, path := recoveryRoot(t, testCase.bytes)
			harness, err := tryBoot(t, root, nil)
			requireBootCode(t, err, testCase.code)
			if harness != nil {
				t.Fatal("a refused startup returned a harness")
			}
			if readUnit(t, path) != testCase.bytes {
				t.Fatal("the refused store was rewritten")
			}
			repaired := v1UnitOf(t, map[string]any{"a-good": oldRecoveryTask(), "z-broken": repairedRecoveryTask()})
			writeUnit(t, path, repaired)
			recovered := boot(t, root, nil)
			good, ok := mustGet(t, recovered.service.tasks, "a-good")
			if !ok {
				t.Fatal("the repaired store lost a-good")
			}
			if good.Status != StatusActive || good.Record.ID != "a-good" {
				t.Fatalf("unexpected restored row %+v", good)
			}
			// A delivered one-shot rule ends; its receipt now names the Session
			// that accepted it.
			broken, ok := mustGet(t, recovered.service.tasks, "z-broken")
			if !ok {
				t.Fatal("the repaired store lost z-broken")
			}
			if broken.Status != StatusEnded || broken.LastDelivery == nil ||
				broken.LastDelivery.TargetSessionID != "original" {
				t.Fatalf("unexpected repaired row %+v", broken)
			}
			if entries := recovered.service.Catalog(); len(entries) != 2 {
				t.Fatalf("catalog %d", len(entries))
			}
			if readUnit(t, path) != repaired {
				t.Fatal("the recovered store was rewritten")
			}
		})
	}
}

func TestRecoveryRejectsAnInvalidTaskFileThenStartsAfterRepair(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	rule, err := CreateAfterScheduleRecord("kept", "Keep me", 60, now, "Keep me")
	if err != nil {
		t.Fatal(err)
	}
	valid := boundWithFields(t, "original", rule, nil)
	validValue := mustObject(t, valid)

	versionThree := v1UnitOf(t, map[string]any{"kept": validValue})
	versionThree = strings.Replace(versionThree, `"version": 1`, `"version": 3`, 1)
	withoutRecord := map[string]any{}
	for key, item := range validValue {
		if key != "record" {
			withoutRecord[key] = item
		}
	}
	withoutRecord["status"] = "inactive"

	cases := []struct {
		name  string
		bytes string
		code  string
	}{
		{"malformed", "{broken json", "malformed-medium"},
		{"version", versionThree, "version-mismatch"},
		{"invalid", v1UnitOf(t, map[string]any{"kept": withoutRecord}), "invalid-record"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root, path := recoveryRoot(t, testCase.bytes)
			_, err := tryBoot(t, root, nil)
			requireBootCode(t, err, testCase.code)
			if readUnit(t, path) != testCase.bytes {
				t.Fatal("the refused task file was rewritten")
			}
			writeUnit(t, path, v1UnitOf(t, map[string]any{"kept": validValue}))
			repaired := boot(t, root, nil)
			active := true
			page, err := repaired.service.List(ScheduleListRequest{Active: &active})
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != 1 || page.Items[0].ID != rule.ID {
				t.Fatalf("unexpected page %+v", page.Items)
			}
		})
	}
}

func TestRecoveryRejectsMalformedEarlierHistory(t *testing.T) {
	receiptValue := repairedRecoveryTask()["lastDelivery"].(map[string]any)
	withRecord := func(prompt any) map[string]any {
		value := map[string]any{}
		for key, item := range receiptValue {
			value[key] = item
		}
		if prompt != nil {
			value["prompt"] = prompt
		}
		return value
	}
	cases := map[string]any{
		"null":                    nil,
		"array":                   []any{},
		"emptyObject":             map[string]any{},
		"stringUnavailable":       map[string]any{"records": []any{}, "earlierRecordsUnavailable": "true"},
		"stringPruned":            map[string]any{"records": []any{}, "earlierRecordsUnavailable": false, "earlierRecordsPruned": "true"},
		"extraMember":             map[string]any{"records": []any{}, "earlierRecordsUnavailable": false, "extra": true},
		"missingUnavailable":      map[string]any{"records": []any{receiptValue}, "earlierRecordsUnavailable": nil},
		"numericPrompt":           map[string]any{"records": []any{withRecord(float64(42))}, "earlierRecordsUnavailable": false},
		"extraRecordMember":       map[string]any{"records": []any{merge(withRecord(nil), map[string]any{"extra": true})}, "earlierRecordsUnavailable": false},
		"paddedMessageID":         map[string]any{"records": []any{merge(receiptValue, map[string]any{"messageId": " padded "})}, "earlierRecordsUnavailable": false},
		"impossibleDeliveredAt":   map[string]any{"records": []any{merge(receiptValue, map[string]any{"deliveredAt": "2026-02-30T00:00:00.000Z"})}, "earlierRecordsUnavailable": false},
		"duplicateReceipts":       map[string]any{"records": []any{receiptValue, receiptValue}, "earlierRecordsUnavailable": false},
		"emptyHistoryWithReceipt": map[string]any{"records": []any{}, "earlierRecordsUnavailable": false},
		"differentMessageID":      map[string]any{"records": []any{merge(receiptValue, map[string]any{"messageId": "different"})}, "earlierRecordsUnavailable": false},
		"earlierScheduled":        map[string]any{"records": []any{merge(receiptValue, map[string]any{"scheduledAt": "2026-09-15T19:00:00.000Z"})}, "earlierRecordsUnavailable": false},
		"earlierDelivered":        map[string]any{"records": []any{merge(receiptValue, map[string]any{"deliveredAt": "2026-09-15T19:00:00.000Z"})}, "earlierRecordsUnavailable": false},
	}
	for name, history := range cases {
		row := repairedRecoveryTask()
		row["deliveryHistory"] = history
		bytes := v1UnitOf(t, map[string]any{"z-broken": row})
		root, path := recoveryRoot(t, bytes)
		_, err := tryBoot(t, root, nil)
		if err == nil {
			t.Fatalf("history %q was accepted", name)
		}
		var domainErr *storagedomain.DomainError
		if !errors.As(err, &domainErr) || domainErr.Code != storagedomain.CodeInvalidRecord ||
			domainErr.Detail == nil || domainErr.Detail.Table != "tasks" || domainErr.Detail.Key != "z-broken" {
			t.Fatalf("history %q: unexpected failure %v", name, err)
		}
		if readUnit(t, path) != bytes {
			t.Fatalf("history %q: the earlier file was rewritten", name)
		}
	}
}

func TestRecoveryReadsEarlierHistoryWithoutRewritingTheFile(t *testing.T) {
	for _, hasReceipt := range []bool{true, false} {
		name := "without"
		if hasReceipt {
			name = "with"
		}
		t.Run(name, func(t *testing.T) {
			legacy := repairedRecoveryTask()
			if !hasReceipt {
				legacy = oldRecoveryTask()
				legacy["status"] = "inactive"
			}
			bytes := v1UnitOf(t, map[string]any{legacy["record"].(map[string]any)["id"].(string): legacy})
			root, path := recoveryRoot(t, bytes)
			harness := boot(t, root, nil)
			id := legacy["record"].(map[string]any)["id"].(string)
			history, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: id, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			page, ok := history.(ScheduleDeliveryHistoryPage)
			if !ok {
				t.Fatalf("unexpected history result %T", history)
			}
			if page.ID != id || !page.EarlierRecordsUnavailable || page.EarlierRecordsPruned {
				t.Fatalf("unexpected page %+v", page)
			}
			if page.Retention.Days != 30 || page.Retention.Records != 200 {
				t.Fatalf("unexpected retention %+v", page.Retention)
			}
			wantRecords := 0
			if hasReceipt {
				wantRecords = 1
				if page.Records[0].TargetSessionID != "original" || page.Records[0].MessageID != "original-message" {
					t.Fatalf("unexpected record %+v", page.Records[0])
				}
			}
			if len(page.Records) != wantRecords {
				t.Fatalf("records %d", len(page.Records))
			}
			// Only a delivered one-shot rule ends; an inactive rule without a
			// delivery is paused.
			stored, ok := mustGet(t, harness.service.tasks, id)
			if !ok || stored.Status != StatusEnded {
				t.Fatalf("unexpected status %q", stored.Status)
			}
			if harness.changeCount() != 0 {
				t.Fatalf("change notifications %d", harness.changeCount())
			}
			if harness.controller.resolveCount() != 0 {
				t.Fatalf("resolutions %d", harness.controller.resolveCount())
			}
			if readUnit(t, path) != bytes {
				t.Fatal("the earlier file was rewritten")
			}
			if err := harness.ctx.DisposeAll(); err != nil {
				t.Fatal(err)
			}
			if readUnit(t, path) != bytes {
				t.Fatal("the earlier file was rewritten on shutdown")
			}
		})
	}
}

func TestRecoveryReadsAHandAuthoredDailyAliasWithoutRewriting(t *testing.T) {
	daily := map[string]any{
		"sessionId": "daily-session", "status": "active",
		"record": map[string]any{
			"id": "daily", "kind": "daily", "title": "Keep the committed target",
			"prompt": "Keep the committed target", "time": "12:00:00.250", "timeZone": "US/Eastern",
			"scheduledAt": "2026-12-01T13:30:00.125Z",
		},
		"lastDelivery": map[string]any{
			"scheduledAt": "2026-09-15T16:00:00.250Z", "deliveredAt": "2026-09-15T16:00:01.000Z",
			"messageId": "daily-message",
		},
	}
	bytes := v1UnitOf(t, map[string]any{"daily": daily})
	root, path := recoveryRoot(t, bytes)
	harness := boot(t, root, nil)
	entries := harness.service.Catalog()
	if len(entries) != 1 {
		t.Fatalf("catalog %d", len(entries))
	}
	entry := entries[0]
	if entry.ID != "daily" || entry.Status != StatusActive || entry.Target.Kind != TargetSession ||
		entry.Target.SessionID != "daily-session" || entry.LastDelivery == nil ||
		entry.LastDelivery.TargetSessionID != "daily-session" {
		t.Fatalf("unexpected entry %+v", entry)
	}
	if entry.Time != "12:00:00.250" || entry.TimeZone != "US/Eastern" ||
		entry.ScheduledAt != "2026-12-01T13:30:00.125Z" {
		t.Fatalf("unexpected rule %+v", entry.ScheduleRecord)
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatalf("resolutions %d", harness.controller.resolveCount())
	}
	if readUnit(t, path) != bytes {
		t.Fatal("the earlier file was rewritten")
	}
	imported := readUnit(t, path)
	if err := harness.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	reopened := boot(t, root, nil)
	entries = reopened.service.Catalog()
	if len(entries) != 1 || entries[0].ID != "daily" {
		t.Fatalf("unexpected reopened catalog %+v", entries)
	}
	if readUnit(t, path) != bytes || readUnit(t, path) != imported {
		t.Fatal("the earlier file was rewritten after reopen")
	}
}

func TestRecoveryInitializesAnExplicitlyActivatedService(t *testing.T) {
	// DSH's `direct: true` constructs the service and runs its init instead of
	// registering the plugin; Go's ActivateWith is that same path.
	root := t.TempDir()
	harness := boot(t, root, nil)
	if entries := harness.service.Catalog(); len(entries) != 0 {
		t.Fatalf("catalog %d", len(entries))
	}
	if harness.controller.resolveCount() != 0 {
		t.Fatalf("resolutions %d", harness.controller.resolveCount())
	}
	if harness.clock.timerCount() != 0 {
		t.Fatalf("timers %d", harness.clock.timerCount())
	}
	if entries, err := harness.service.tasks.Entries(); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected entries %d (%v)", len(entries), err)
	}
}
