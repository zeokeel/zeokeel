// Port of DSH packages/schedule/schedule/tests/storage-evolution.spec.ts and
// tests/malformed-unit.spec.ts, plus the management surface of
// tests/management.spec.ts that does not need a live Agent.

package schedule

import (
	"encoding/json"
	"strings"
	"testing"
)

// v1Unit renders one version-1 envelope holding a single task row.
func v1Unit(t *testing.T, id string, row map[string]any) string {
	t.Helper()
	document := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 1},
		"global": nil,
		"tables": map[string]any{"tasks": map[string]any{id: row}},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded) + "\n"
}

// sevenRecords builds one record of every kind at the fixture time.
func sevenRecords(t *testing.T) []ScheduleRecord {
	t.Helper()
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	records := make([]ScheduleRecord, 0, 7)
	append_ := func(record ScheduleRecord, err error) {
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	append_(CreateAfterScheduleRecord("retained", "Audit", 3600, now, "Audit"))
	append_(CreateAtScheduleRecord("retained", "Audit", mustAt(t, "2026-09-16T01:00:00Z"), now, "Audit"))
	append_(CreateEveryScheduleRecord("retained", "Audit", 61, now, "Audit"))
	append_(CreateDailyScheduleRecord("retained", "Audit", DailyInput{Time: "09:00:00.123", TimeZone: "Asia/Shanghai"}, now, "Audit"))
	append_(CreateWeeklyScheduleRecord("retained", "Audit",
		WeeklyInput{Time: "09:00:01", TimeZone: "UTC", Weekdays: []any{1.0, 5.0}}, now, "Audit"))
	append_(CreateCronScheduleRecord("retained", "Audit", CronInput{Expression: "0 9 1 * 1", TimeZone: "UTC"}, now, "Audit"))
	append_(CreateRRuleScheduleRecord("retained", "Audit", "Audit",
		"DTSTART:20260916T090000Z\nRRULE:FREQ=DAILY", now))
	return records
}

func TestReadsVersionOneRowsAndWritesTheCurrentShapeOnAnEdit(t *testing.T) {
	for _, record := range sevenRecords(t) {
		t.Run(record.Kind, func(t *testing.T) {
			root := t.TempDir()
			path := root + "/schedule.json"
			bytes := v1Unit(t, "retained", map[string]any{"record": record, "sessionId": "original"})
			writeUnit(t, path, bytes)
			harness := boot(t, root, nil)

			viewed, err := harness.service.View(ScheduleViewRequest{ID: "retained"})
			if err != nil {
				t.Fatal(err)
			}
			entry, ok := viewed.(ScheduleCatalogEntry)
			if !ok {
				t.Fatalf("unexpected view result %T", viewed)
			}
			if entry.Target.Kind != TargetSession || entry.Target.SessionID != "original" || entry.Status != StatusActive {
				t.Fatalf("unexpected entry: %+v", entry)
			}
			if !sameRecord(entry.ScheduleRecord, record) {
				t.Fatalf("the record changed: %+v", entry.ScheduleRecord)
			}
			if got := readUnit(t, path); got != bytes {
				t.Fatal("a read modified the store")
			}
			if harness.persistence.statsCount() != 0 {
				t.Fatal("a read inspected Session persistence")
			}

			title := record.Title
			edited, err := harness.service.Edit(ScheduleEditRequest{
				ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			editedEntry, ok := edited.(ScheduleCatalogEntry)
			if !ok || !sameRecord(editedEntry.ScheduleRecord, record) {
				t.Fatalf("unexpected edited entry: %+v", edited)
			}
			text := readUnit(t, path)
			if version := unitVersion(t, text); version != 2 {
				t.Fatalf("want envelope version 2, got %d", version)
			}
			rows := storedRows(t, text)
			row, ok := rows["retained"].(map[string]any)
			if !ok {
				t.Fatalf("the edited row is missing: %v", rows)
			}
			if _, present := row["sessionId"]; present {
				t.Fatal("the current shape keeps no sessionId")
			}
			if target, _ := row["target"].(map[string]any); target["kind"] != TargetSession || target["sessionId"] != "original" {
				t.Fatalf("unexpected stored target: %v", row["target"])
			}
			if _, present := row["createdAt"]; present {
				t.Fatal("an absent createdAt must stay absent")
			}
			if !sameRecord(mustRecord(t, row["record"]), record) {
				t.Fatalf("the stored record changed: %v", row["record"])
			}
			// A stale revision is refused without touching the store.
			title = "Stale"
			result, err := harness.service.Edit(ScheduleEditRequest{
				ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
				ExpectedUpdatedAt: OptionalString{Present: true},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if conflict, ok := result.(ScheduleConflictResult); !ok || conflict.Code != CodeScheduleConflict {
				t.Fatalf("want schedule_conflict, got %+v", result)
			}
		})
	}
}

// mustRecord decodes one stored record map.
func mustRecord(t *testing.T, value any) ScheduleRecord {
	t.Helper()
	record, err := DecodeScheduleRecord(rawObjectOf(t, value.(map[string]any)))
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestIgnoresAFormerSessionBindingWhenAnExplicitTargetExists(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	bytes := v1Unit(t, "retained", map[string]any{
		"record": record, "sessionId": map[string]any{"ignored": true},
		"target": map[string]any{"kind": "session", "sessionId": "chosen"},
	})
	writeUnit(t, path, bytes)
	harness := boot(t, root, nil)
	viewed, err := harness.service.View(ScheduleViewRequest{ID: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	entry := viewed.(ScheduleCatalogEntry)
	if entry.Target.SessionID != "chosen" {
		t.Fatalf("unexpected target: %+v", entry.Target)
	}
	if readUnit(t, path) != bytes {
		t.Fatal("a read modified the store")
	}
	title := "Edited"
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
	}, nil); err != nil {
		t.Fatal(err)
	}
	rows := storedRows(t, readUnit(t, path))
	if _, present := rows["retained"].(map[string]any)["sessionId"]; present {
		t.Fatal("the current shape keeps no sessionId")
	}
}

func TestReservesOneStableDefaultDestinationAcrossReadsAndRestart(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	writeUnit(t, path, v1Unit(t, "retained", map[string]any{"record": record}))
	first := boot(t, root, nil)
	viewed, err := first.service.View(ScheduleViewRequest{ID: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	before := viewed.(ScheduleCatalogEntry)
	if before.Target.Kind != TargetNewOnce || before.Target.SessionID != DefaultSessionID("retained") {
		t.Fatalf("unexpected default destination: %+v", before.Target)
	}
	again, err := first.service.View(ScheduleViewRequest{ID: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	if !sameEntry(again.(ScheduleCatalogEntry), before) {
		t.Fatal("the reserved destination must be stable")
	}
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	second := boot(t, root, nil)
	reopened, err := second.service.View(ScheduleViewRequest{ID: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	if !sameEntry(reopened.(ScheduleCatalogEntry), before) {
		t.Fatal("the reserved destination must survive a restart")
	}
	if strings.Contains(readUnit(t, path), "target") {
		t.Fatal("a read must not persist the reserved destination")
	}
}

// sameEntry is deep equality of two catalog entries.
func sameEntry(left, right ScheduleCatalogEntry) bool {
	leftEncoded, errLeft := json.Marshal(left)
	rightEncoded, errRight := json.Marshal(right)
	return errLeft == nil && errRight == nil && string(leftEncoded) == string(rightEncoded)
}

func TestRetainsOriginalDestinationsAndUnavailableHistoryBeforeRetargeting(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	receipt := map[string]any{
		"scheduledAt": "2026-09-15T09:00:00.000Z", "deliveredAt": "2026-09-15T09:00:01.000Z",
		"messageId": "old-delivery",
	}
	writeUnit(t, path, v1Unit(t, "retained", map[string]any{
		"record": record, "sessionId": "original", "lastDelivery": receipt,
	}))
	harness := boot(t, root, nil)
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: "retained", Action: EditUpdate,
		Patch: &SchedulePatch{Target: &ScheduleTargetRequest{Kind: TargetNew}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	page, err := harness.service.History(ScheduleDeliveryHistoryRequest{ID: "retained", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	history := page.(ScheduleDeliveryHistoryPage)
	if len(history.Records) != 1 || history.Records[0].TargetSessionID != "original" ||
		history.Records[0].MessageID != "old-delivery" || !history.EarlierRecordsUnavailable ||
		history.EarlierRecordsPruned {
		t.Fatalf("unexpected history: %+v", history)
	}
	row := storedRows(t, readUnit(t, path))["retained"].(map[string]any)
	last := row["lastDelivery"].(map[string]any)
	if last["targetSessionId"] != "original" {
		t.Fatalf("the stored receipt lost its destination: %v", last)
	}
	retained := row["deliveryHistory"].(map[string]any)["records"].([]any)
	if len(retained) != 1 || retained[0].(map[string]any)["targetSessionId"] != "original" {
		t.Fatalf("the stored history lost its destination: %v", retained)
	}
}

func TestKeepsVersionOneBytesAfterAnInvalidTimingReplacement(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	bytes := v1Unit(t, "retained", map[string]any{"record": record})
	writeUnit(t, path, bytes)
	harness := boot(t, root, nil)
	for _, value := range []string{
		`{"kind":"cron","cron":{"expression":"","time_zone":"UTC"}}`,
		`{"kind":"rrule","rrule":""}`,
		`{"kind":"rrule","rrule":"DTSTART:20260916T090000Z\nRRULE:FREQ=SECONDLY"}`,
	} {
		var timing ScheduleTiming
		if err := json.Unmarshal([]byte(value), &timing); err != nil {
			t.Fatal(err)
		}
		if _, err := harness.service.Edit(ScheduleEditRequest{
			ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Timing: &timing},
		}, nil); err == nil {
			t.Fatalf("invalid timing %s was accepted", value)
		}
		if readUnit(t, path) != bytes {
			t.Fatalf("a rejected edit modified the store after %s", value)
		}
	}
	title := record.Title
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
		ExpectedUpdatedAt: OptionalString{Present: true},
	}, nil); err != nil {
		t.Fatal(err)
	}
	text := readUnit(t, path)
	if unitVersion(t, text) != 2 {
		t.Fatal("a valid save upgrades the envelope")
	}
	if !sameRecord(mustRecord(t, storedRows(t, text)["retained"].(map[string]any)["record"]), record) {
		t.Fatal("the record changed")
	}
}

func TestRecognizesInactiveRowsAsEndedAndResumesThem(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	writeUnit(t, path, v1Unit(t, "retained", map[string]any{
		"record": record, "sessionId": "original", "status": "inactive",
	}))
	harness := boot(t, root, nil)
	harness.addStoredSession("original")
	viewed, err := harness.service.View(ScheduleViewRequest{ID: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	if viewed.(ScheduleCatalogEntry).Status != StatusEnded {
		t.Fatalf("inactive must read as ended: %+v", viewed)
	}
	harness.clock.Set(mustMillis(t, "2026-10-02T00:00:00Z"))
	activating := true
	resumed, err := harness.service.Edit(ScheduleEditRequest{
		ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Active: &activating},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := resumed.(ScheduleCatalogEntry)
	if entry.Status != StatusActive || entry.Kind != KindCron || entry.Expression != record.Expression ||
		entry.ScheduledAt != "2026-10-05T09:00:00.000Z" {
		t.Fatalf("unexpected resumed entry: %+v", entry)
	}
}

func TestRejectsAnUnsupportedEnvelopeVersion(t *testing.T) {
	for _, version := range []int{0, 3} {
		root := t.TempDir()
		path := root + "/schedule.json"
		record := sevenRecords(t)[5]
		text := v1Unit(t, "retained", map[string]any{"record": record, "sessionId": "original"})
		text = strings.Replace(text, `"version": 1`, `"version": `+jsNumber(float64(version)), 1)
		writeUnit(t, path, text)
		if _, err := tryBoot(t, root, nil); err == nil {
			t.Fatalf("version %d must be refused", version)
		}
		if readUnit(t, path) != text {
			t.Fatalf("version %d was modified", version)
		}
	}
}

func TestRejectsACorruptSessionBinding(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	text := v1Unit(t, "retained", map[string]any{"record": record, "sessionId": ""})
	writeUnit(t, path, text)
	if _, err := tryBoot(t, root, nil); err == nil {
		t.Fatal("an empty stored Session binding must be refused")
	}
	if readUnit(t, path) != text {
		t.Fatal("the store was modified")
	}
}

func TestRefusesToInventAHistoricalReceiptDestination(t *testing.T) {
	for _, target := range []any{nil, map[string]any{"kind": TargetNewOnce}, map[string]any{"kind": TargetNew}} {
		root := t.TempDir()
		path := root + "/schedule.json"
		row := map[string]any{
			"record": sevenRecords(t)[5],
			"lastDelivery": map[string]any{
				"scheduledAt": "2026-09-15T09:00:00.000Z", "deliveredAt": "2026-09-15T09:00:01.000Z",
				"messageId": "unknown-destination",
			},
		}
		if target != nil {
			row["target"] = target
		}
		text := v1Unit(t, "retained", row)
		writeUnit(t, path, text)
		if _, err := tryBoot(t, root, nil); err == nil {
			t.Fatalf("target %v must be refused", target)
		}
		if readUnit(t, path) != text {
			t.Fatal("the store was modified")
		}
	}
}

func TestNormalizesOnlyTheEditedRow(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	record := sevenRecords(t)[5]
	untouchedRecord := record
	untouchedRecord.ID = "untouched"
	first := map[string]any{"record": record, "sessionId": "original"}
	second := map[string]any{"record": untouchedRecord, "sessionId": "other"}
	document := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 1},
		"global": nil,
		"tables": map[string]any{"tasks": map[string]any{"retained": first, "untouched": second}},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeUnit(t, path, string(encoded)+"\n")
	harness := boot(t, root, nil)
	title := "Edited"
	if _, err := harness.service.Edit(ScheduleEditRequest{
		ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
	}, nil); err != nil {
		t.Fatal(err)
	}
	rows := storedRows(t, readUnit(t, path))
	if _, present := rows["retained"].(map[string]any)["sessionId"]; present {
		t.Fatal("the edited row keeps no sessionId")
	}
	other := rows["untouched"].(map[string]any)
	if other["sessionId"] != "other" {
		t.Fatalf("an untouched row must not be rewritten: %v", other)
	}
	if err := harness.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	reopened := boot(t, root, nil)
	viewed, err := reopened.service.View(ScheduleViewRequest{ID: "untouched"})
	if err != nil {
		t.Fatal(err)
	}
	entry := viewed.(ScheduleCatalogEntry)
	if entry.Target.Kind != TargetSession || entry.Target.SessionID != "other" {
		t.Fatalf("unexpected untouched target: %+v", entry.Target)
	}
	title = "Now edited"
	if _, err := reopened.service.Edit(ScheduleEditRequest{
		ID: "untouched", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
	}, nil); err != nil {
		t.Fatal(err)
	}
	text := readUnit(t, path)
	if unitVersion(t, text) != 2 {
		t.Fatal("the envelope must be current")
	}
	row := storedRows(t, text)["untouched"].(map[string]any)
	if _, present := row["sessionId"]; present {
		t.Fatal("the edited row keeps no sessionId")
	}
	target := row["target"].(map[string]any)
	if target["kind"] != TargetSession || target["sessionId"] != "other" {
		t.Fatalf("unexpected stored target: %v", target)
	}
}

func TestReadsAndEditsCurrentRowsWithoutChangingTheirTimingType(t *testing.T) {
	for _, record := range []ScheduleRecord{sevenRecords(t)[5], sevenRecords(t)[6]} {
		for _, target := range []string{TargetNewOnce, TargetNew} {
			t.Run(record.Kind+"-"+target, func(t *testing.T) {
				root := t.TempDir()
				path := root + "/schedule.json"
				document := map[string]any{
					"unit":   map[string]any{"name": "schedule", "version": 2},
					"global": nil,
					"tables": map[string]any{"tasks": map[string]any{
						"retained": map[string]any{"record": record, "target": map[string]any{"kind": target}},
					}},
				}
				encoded, err := json.MarshalIndent(document, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				bytes := string(encoded) + "\n"
				writeUnit(t, path, bytes)
				harness := boot(t, root, nil)
				viewed, err := harness.service.View(ScheduleViewRequest{ID: "retained"})
				if err != nil {
					t.Fatal(err)
				}
				entry := viewed.(ScheduleCatalogEntry)
				if !sameRecord(entry.ScheduleRecord, record) || entry.Target.Kind != target {
					t.Fatalf("unexpected entry: %+v", entry)
				}
				if target == TargetNew {
					if len(entry.InvolvedSessionIDs) != 0 {
						t.Fatalf("a new target involves no Session: %+v", entry.InvolvedSessionIDs)
					}
				} else if len(entry.InvolvedSessionIDs) != 1 {
					t.Fatalf("a create-once target involves its reserved Session: %+v", entry.InvolvedSessionIDs)
				}
				if readUnit(t, path) != bytes {
					t.Fatal("a read modified the store")
				}
				title := "Current"
				if _, err := harness.service.Edit(ScheduleEditRequest{
					ID: "retained", Action: EditUpdate, Patch: &SchedulePatch{Title: &title},
				}, nil); err != nil {
					t.Fatal(err)
				}
				row := storedRows(t, readUnit(t, path))["retained"].(map[string]any)
				want := record
				want.Title = "Current"
				if !sameRecord(mustRecord(t, row["record"]), want) {
					t.Fatalf("unexpected stored record: %v", row["record"])
				}
			})
		}
	}
}

// Malformed unit documents (tests/malformed-unit.spec.ts).

func TestRefusesAnArrayShapedTablesMap(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	text := "{\n  \"unit\": {\n    \"name\": \"schedule\",\n    \"version\": 1\n  },\n  \"global\": null,\n" +
		"  \"tables\": [\n    {\n      \"tasks\": {\n        \"kept\": {\n          \"sessionId\": \"session-1\",\n" +
		"          \"record\": {\n            \"id\": \"kept\",\n            \"kind\": \"at\",\n            \"title\": \"Keep me\",\n" +
		"            \"prompt\": \"Keep me\",\n            \"scheduledAt\": \"2099-01-01T00:00:00.000Z\"\n          },\n" +
		"          \"status\": \"active\"\n        }\n      }\n    }\n  ]\n}\n"
	writeUnit(t, path, text)
	_, err := tryBoot(t, root, nil)
	if err == nil {
		t.Fatal("an array-shaped tables map must be refused")
	}
	if readUnit(t, path) != text {
		t.Fatal("the malformed store was modified")
	}
}

func TestRefusesATaskDocumentThatFailsTheTaskSchema(t *testing.T) {
	root := t.TempDir()
	path := root + "/schedule.json"
	text := v1Unit(t, "kept", map[string]any{"sessionId": "session-1", "status": "active"})
	writeUnit(t, path, text)
	_, err := tryBoot(t, root, nil)
	if err == nil {
		t.Fatal("a row without a record must be refused")
	}
	if readUnit(t, path) != text {
		t.Fatal("the invalid store was modified")
	}
}
