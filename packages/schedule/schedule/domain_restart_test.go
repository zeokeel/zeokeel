// Port of DSH packages/schedule/schedule/tests/domain-restart.spec.ts.
//
// Schedule survives closing all domain handles independently of Session
// activation: durable rules, receipts, and zone aliases reopen unchanged, and
// malformed rows are refused while opening.

package schedule

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

// openScheduleDomain opens one Schedule domain over root through a fresh
// storage composition (DSH's `open(root)`).
func openScheduleDomain(t *testing.T, root string) (storagedomain.Typed[ScheduleTask], cordis.Context) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	if _, err := hub.Backend.Register("json", storagejson.NewJSONStorageBackend(root)); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
	domain, err := facility.Open(ScheduleDomain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = domain.Close() })
	return storagedomain.TypedTable[ScheduleTask](mustTable(t, domain)), ctx
}

// mustTable reads one domain table.
func mustTable(t *testing.T, domain *storagedomain.Domain) *storagedomain.KvTable {
	t.Helper()
	table, err := domain.Table("tasks")
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// mustGet reads one stored row.
func mustGet(t *testing.T, table storagedomain.Typed[ScheduleTask], id string) (ScheduleTask, bool) {
	t.Helper()
	value, ok, err := table.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return value, ok
}

// receiptOfSession builds one saved receipt naming its target Session.
func receiptOfSession(sessionID, scheduledAt, deliveredAt, messageID string) ScheduleDeliveryReceipt {
	return ScheduleDeliveryReceipt{
		ScheduledAt: scheduledAt, DeliveredAt: deliveredAt, MessageID: messageID, TargetSessionID: sessionID,
	}
}

func TestDomainRestartReopensBindingsAndCoalescesAnOverdueSchedule(t *testing.T) {
	root := t.TempDir()
	createdAt := mustMillis(t, "2026-09-16T00:00:00.000Z")
	rule, err := CreateEveryScheduleRecord("persisted", "Check progress", 300, createdAt, "Check progress")
	if err != nil {
		t.Fatal(err)
	}
	task := boundWithFields(t, "cold-session", rule, nil)
	first, _ := openScheduleDomain(t, root)
	if err := first.Put(rule.ID, task); err != nil {
		t.Fatal(err)
	}
	second, _ := openScheduleDomain(t, root)
	stored, ok := mustGet(t, second, rule.ID)
	if !ok {
		t.Fatal("the task did not reopen")
	}
	requireTaskEqual(t, "reopened task", stored, task)
	occurrence, err := ResolveEveryOccurrence(stored.Record, createdAt+3_600_000)
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != "2026-09-16T01:00:00.000Z" || occurrence.NextScheduledAt != "2026-09-16T01:05:00.000Z" {
		t.Fatalf("unexpected occurrence %+v", occurrence)
	}
	if _, err := second.Delete(rule.ID); err != nil {
		t.Fatal(err)
	}
	third, _ := openScheduleDomain(t, root)
	if entries, err := third.Entries(); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected entries %d (%v)", len(entries), err)
	}
}

func TestDomainRestartRetainsAnEndedTaskInJSONStorage(t *testing.T) {
	root := t.TempDir()
	rule, err := CreateAfterScheduleRecord("ended", "Delivered", 1, mustMillis(t, "2026-09-16T00:00:00.000Z"), "Delivered")
	if err != nil {
		t.Fatal(err)
	}
	delivered := receiptOfSession("original", rule.ScheduledAt, "2026-09-16T00:00:02.000Z", "delivered-message")
	task := boundWithFields(t, "original", rule, func(task *ScheduleTask) {
		task.Status = StatusEnded
		task.LastDelivery = &delivered
		task.DeliveryHistory = ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{
			{ScheduleDeliveryReceipt: delivered, Prompt: stringPtr("Delivered")},
		}}
	})
	first, _ := openScheduleDomain(t, root)
	if err := first.Put(rule.ID, task); err != nil {
		t.Fatal(err)
	}
	second, _ := openScheduleDomain(t, root)
	stored, ok := mustGet(t, second, rule.ID)
	if !ok {
		t.Fatal("the ended task did not reopen")
	}
	requireTaskEqual(t, "reopened ended task", stored, task)
	if _, err := second.Delete(rule.ID); err != nil {
		t.Fatal(err)
	}
	third, _ := openScheduleDomain(t, root)
	if entries, err := third.Entries(); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected entries %d (%v)", len(entries), err)
	}
}

func TestDomainRestartReopensDailyTasksAlongsideEveryKind(t *testing.T) {
	root := t.TempDir()
	createdAt := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily, err := CreateDailyScheduleRecord("daily-active", "Daily check",
		DailyInput{Time: "08:30:00.125", TimeZone: "Asia/Shanghai"}, createdAt, "Daily check")
	if err != nil {
		t.Fatal(err)
	}
	previous := receiptOfSession("daily-session", "2026-09-15T00:30:00.125Z", "2026-09-15T00:30:02.000Z", "previous-daily")
	final := receiptOfSession("ended-session", "9999-12-31T23:59:59.999Z", "9999-12-31T23:59:59.999Z", "final-daily")
	history := func(latest ScheduleDeliveryReceipt) ScheduleDeliveryHistory {
		return ScheduleDeliveryHistory{
			Records:                   []ScheduleDeliveryRecord{{ScheduleDeliveryReceipt: latest}},
			EarlierRecordsUnavailable: true,
		}
	}
	endedDaily, err := CreateDailyScheduleRecord("daily-ended", "Final daily",
		DailyInput{Time: "23:59:59.999", TimeZone: "UTC"}, mustMillis(t, "9999-12-31T00:00:00.000Z"), "Final daily")
	if err != nil {
		t.Fatal(err)
	}
	after, err := CreateAfterScheduleRecord("old-after", "Delay", 60, createdAt, "Delay")
	if err != nil {
		t.Fatal(err)
	}
	at, err := CreateAtScheduleRecord("old-at", "Absolute", json.RawMessage(`"2026-09-16T01:00:00Z"`), createdAt, "Absolute")
	if err != nil {
		t.Fatal(err)
	}
	every, err := CreateEveryScheduleRecord("old-every", "Fixed rate", 300, createdAt, "Fixed rate")
	if err != nil {
		t.Fatal(err)
	}
	records := []ScheduleTask{
		boundWithFields(t, "daily-session", daily, func(task *ScheduleTask) {
			task.LastDelivery = &previous
			task.DeliveryHistory = history(previous)
		}),
		boundWithFields(t, "ended-session", endedDaily, func(task *ScheduleTask) {
			task.Status = StatusEnded
			task.LastDelivery = &final
			task.DeliveryHistory = history(final)
		}),
		boundWithFields(t, "after-session", after, nil),
		boundWithFields(t, "at-session", at, nil),
		boundWithFields(t, "every-session", every, nil),
	}
	first, _ := openScheduleDomain(t, root)
	for _, task := range records {
		if err := first.Put(task.Record.ID, task); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := openScheduleDomain(t, root)
	entries, err := second.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(records) {
		t.Fatalf("entries %d", len(entries))
	}
	for _, task := range records {
		stored, ok := mustGet(t, second, task.Record.ID)
		if !ok {
			t.Fatalf("row %q did not reopen", task.Record.ID)
		}
		requireTaskEqual(t, "reopened "+task.Record.ID, stored, task)
	}
	stored, _ := mustGet(t, second, daily.ID)
	occurrence, err := ResolveDailyOccurrence(stored.Record, mustMillis(t, "2026-09-18T02:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != "2026-09-18T00:30:00.125Z" || occurrence.NextScheduledAt != "2026-09-19T00:30:00.125Z" {
		t.Fatalf("unexpected occurrence %+v", occurrence)
	}
	again, _ := mustGet(t, second, daily.ID)
	requireTaskEqual(t, "active daily", again, records[0])
}

func TestDomainRestartPreservesAStoredDailyZoneAlias(t *testing.T) {
	root := t.TempDir()
	latest := receiptOfSession("alias-session", "2026-09-15T14:00:00.000Z", "2026-09-15T14:00:03.000Z", "alias-receipt")
	rule := ScheduleRecord{
		ID: "daily-alias", Kind: KindDaily, Title: "Preserve stored rule", Prompt: "Preserve stored rule",
		Time: "09:00:00.000", TimeZone: "US/Eastern", ScheduledAt: "2026-09-16T14:00:00.000Z",
	}
	task := boundWithFields(t, "alias-session", rule, func(task *ScheduleTask) {
		task.LastDelivery = &latest
		task.DeliveryHistory = ScheduleDeliveryHistory{
			Records: []ScheduleDeliveryRecord{{ScheduleDeliveryReceipt: latest}}, EarlierRecordsUnavailable: true,
		}
	})
	first, _ := openScheduleDomain(t, root)
	if err := first.Put(rule.ID, task); err != nil {
		t.Fatal(err)
	}
	second, _ := openScheduleDomain(t, root)
	stored, ok := mustGet(t, second, rule.ID)
	if !ok {
		t.Fatal("the aliased daily task did not reopen")
	}
	requireTaskEqual(t, "reopened alias", stored, task)
	third, _ := openScheduleDomain(t, root)
	stored, ok = mustGet(t, third, rule.ID)
	if !ok {
		t.Fatal("the aliased daily task did not reopen twice")
	}
	requireTaskEqual(t, "reopened alias", stored, task)
}

func TestDomainRestartReopensAWeeklyTaskWithItsAliasAndWeekdays(t *testing.T) {
	root := t.TempDir()
	previous := receiptOfSession("weekly-session", "2026-09-14T12:30:00.125Z", "2026-09-14T12:30:02.000Z", "previous-weekly")
	rule := ScheduleRecord{
		ID: "weekly-alias", Kind: KindWeekly, Title: "Weekly check", Prompt: "Weekly check",
		Time: "08:30:00.125", TimeZone: "US/Eastern", Weekdays: []float64{1, 5},
		ScheduledAt: "2026-09-18T12:30:00.125Z",
	}
	task := boundWithFields(t, "weekly-session", rule, func(task *ScheduleTask) {
		task.LastDelivery = &previous
		task.DeliveryHistory = ScheduleDeliveryHistory{Records: []ScheduleDeliveryRecord{
			{ScheduleDeliveryReceipt: previous, Prompt: stringPtr("Weekly check")},
		}}
	})
	first, _ := openScheduleDomain(t, root)
	if err := first.Put(rule.ID, task); err != nil {
		t.Fatal(err)
	}
	second, _ := openScheduleDomain(t, root)
	stored, ok := mustGet(t, second, rule.ID)
	if !ok {
		t.Fatal("the weekly task did not reopen")
	}
	requireTaskEqual(t, "reopened weekly", stored, task)
	if stored.Record.TimeZone != "US/Eastern" || len(stored.Record.Weekdays) != 2 ||
		stored.Record.ScheduledAt != "2026-09-18T12:30:00.125Z" {
		t.Fatalf("unexpected stored rule %+v", stored.Record)
	}
	occurrence, err := ResolveWeeklyOccurrence(stored.Record, mustMillis(t, "2026-09-18T13:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != stored.Record.ScheduledAt || occurrence.NextScheduledAt != "2026-09-21T12:30:00.125Z" {
		t.Fatalf("unexpected occurrence %+v", occurrence)
	}
	third, _ := openScheduleDomain(t, root)
	stored, ok = mustGet(t, third, rule.ID)
	if !ok {
		t.Fatal("the weekly task did not reopen twice")
	}
	requireTaskEqual(t, "reopened weekly", stored, task)
}

func TestDomainRestartReadsVersionOneTasksWithoutWriting(t *testing.T) {
	root := t.TempDir()
	rule, err := CreateAfterScheduleRecord("legacy-task", "Pending", 1, mustMillis(t, "2026-09-16T00:00:00.000Z"), "Pending")
	if err != nil {
		t.Fatal(err)
	}
	text := v1Unit(t, rule.ID, mustObject(t, map[string]any{"sessionId": "original", "record": rule}))
	path := filepath.Join(root, "schedule.json")
	writeUnit(t, path, text)
	table, _ := openScheduleDomain(t, root)
	stored, ok := mustGet(t, table, rule.ID)
	if !ok {
		t.Fatal("the version-1 row did not open")
	}
	if stored.Status != StatusActive || stored.Target.Kind != TargetSession || stored.Target.SessionID != "original" {
		t.Fatalf("unexpected decoded row %+v", stored)
	}
	if got, want := describeRecord(stored.Record), describeRecord(rule); got != want {
		t.Fatalf("unexpected record %s != %s", got, want)
	}
	if readUnit(t, path) != text {
		t.Fatal("opening a version-1 row rewrote the store")
	}
}

// describeRecord renders one record for a mismatch diagnostic.
func describeRecord(record ScheduleRecord) string {
	encoded, err := json.Marshal(record)
	if err != nil {
		return "<unencodable>"
	}
	return string(encoded)
}

// mustObject decodes one JSON object.
func mustObject(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// parseTaskValue runs the stored-task schema over one JSON value.
func parseTaskValue(t *testing.T, value any) (ScheduleTask, error) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ScheduleTaskSchema.Parse(encoded)
	if err != nil {
		return ScheduleTask{}, err
	}
	task, ok := parsed.(ScheduleTask)
	if !ok {
		t.Fatalf("unexpected parsed type %T", parsed)
	}
	return task, nil
}

// validationStored builds DSH's `stored` fixture of the schema cases.
func validationStored(t *testing.T) ScheduleTask {
	t.Helper()
	rule, err := CreateAfterScheduleRecord("validation", "Validate", 1, mustMillis(t, "2026-09-16T00:00:00.000Z"), "Validate")
	if err != nil {
		t.Fatal(err)
	}
	return boundWithFields(t, "cold", rule, nil)
}

// validationReceipt is DSH's `lastDelivery` fixture.
func validationReceipt(t *testing.T) map[string]any {
	t.Helper()
	rule, err := CreateAfterScheduleRecord("validation", "Validate", 1, mustMillis(t, "2026-09-16T00:00:00.000Z"), "Validate")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"scheduledAt": rule.ScheduledAt, "deliveredAt": "2026-09-16T00:00:02.000Z",
		"messageId": "receipt-message", "targetSessionId": "cold",
	}
}

func TestDomainRestartAcceptsEveryRetainedStatusAndReceipts(t *testing.T) {
	stored := validationStored(t)
	if _, err := parseTaskValue(t, stored); err != nil {
		t.Fatalf("the seeded row was refused: %v", err)
	}
	for _, status := range []string{StatusActive, StatusPaused, StatusEnded} {
		value := mustObject(t, stored)
		value["status"] = status
		value["lastDelivery"] = validationReceipt(t)
		value["deliveryHistory"] = map[string]any{
			"records": []any{validationReceipt(t)}, "earlierRecordsUnavailable": false, "earlierRecordsPruned": false,
		}
		parsed, err := parseTaskValue(t, value)
		if err != nil {
			t.Fatalf("status %q was refused: %v", status, err)
		}
		if parsed.Status != status {
			t.Fatalf("status %q decoded as %q", status, parsed.Status)
		}
	}
}

func TestDomainRestartRejectsMalformedStoredReceipts(t *testing.T) {
	stored := mustObject(t, validationStored(t))
	receiptValue := validationReceipt(t)
	cases := map[string]any{
		"null":            nil,
		"array":           []any{},
		"object":          map[string]any{},
		"noScheduledAt":   omit(receiptValue, "scheduledAt"),
		"noDeliveredAt":   omit(receiptValue, "deliveredAt"),
		"noMessageId":     omit(receiptValue, "messageId"),
		"emptyMessageId":  merge(receiptValue, map[string]any{"messageId": ""}),
		"blankMessageId":  merge(receiptValue, map[string]any{"messageId": "  "}),
		"paddedMessageId": merge(receiptValue, map[string]any{"messageId": " message"}),
		"numericMessage":  merge(receiptValue, map[string]any{"messageId": 42}),
		"extraCompletion": merge(receiptValue, map[string]any{"completion": "done"}),
		"emptyTarget":     merge(receiptValue, map[string]any{"targetSessionId": ""}),
	}
	for name, latest := range cases {
		value := map[string]any{}
		for key, item := range stored {
			value[key] = item
		}
		value["lastDelivery"] = latest
		value["deliveryHistory"] = map[string]any{
			"records": []any{latest}, "earlierRecordsUnavailable": false, "earlierRecordsPruned": false,
		}
		if _, err := parseTaskValue(t, value); err == nil {
			t.Fatalf("receipt %q was accepted", name)
		}
	}
}

// omit copies value without key.
func omit(value map[string]any, key string) map[string]any {
	out := map[string]any{}
	for name, item := range value {
		if name != key {
			out[name] = item
		}
	}
	return out
}

// merge copies value with the replacements.
func merge(value, replacements map[string]any) map[string]any {
	out := map[string]any{}
	for name, item := range value {
		out[name] = item
	}
	for name, item := range replacements {
		out[name] = item
	}
	return out
}

func TestDomainRestartRejectsNoncanonicalStoredInstants(t *testing.T) {
	instants := []string{
		"2026-09-16T00:00:02Z", "2026-09-16T00:00:02.000+00:00", "2026-09-16", "invalid",
		"0000-01-01T00:00:00.000Z", "+010000-01-01T00:00:00.000Z", "2026-02-29T00:00:00.000Z",
		"2026-04-31T00:00:00.000Z", "2026-09-16T24:00:00.000Z", "2026-09-16T00:00:60.000Z",
	}
	for _, instant := range instants {
		for _, key := range []string{"scheduledAt", "deliveredAt"} {
			value := deliveredFixture(t, merge(validationReceipt(t), map[string]any{key: instant}))
			if _, err := parseTaskValue(t, value); err == nil {
				t.Fatalf("instant %q in %s was accepted", instant, key)
			}
		}
		for _, key := range []string{"createdAt", "updatedAt"} {
			value := mustObject(t, validationStored(t))
			value[key] = instant
			if _, err := parseTaskValue(t, value); err == nil {
				t.Fatalf("instant %q in %s was accepted", instant, key)
			}
		}
	}
}

// deliveredFixture builds DSH's `delivered(latest)` value.
func deliveredFixture(t *testing.T, latest map[string]any) map[string]any {
	t.Helper()
	value := mustObject(t, validationStored(t))
	value["lastDelivery"] = latest
	value["deliveryHistory"] = map[string]any{
		"records": []any{latest}, "earlierRecordsUnavailable": false, "earlierRecordsPruned": false,
	}
	return value
}

func TestDomainRestartRequiresTheLatestReceiptAsTheLastDelivery(t *testing.T) {
	stored := mustObject(t, validationStored(t))
	receiptValue := validationReceipt(t)
	withoutLast := deliveredFixture(t, receiptValue)
	delete(withoutLast, "lastDelivery")
	if _, err := parseTaskValue(t, withoutLast); err == nil {
		t.Fatal("history without a last delivery was accepted")
	}
	mismatched := mustObject(t, validationStored(t))
	mismatched["lastDelivery"] = receiptValue
	if _, err := parseTaskValue(t, mismatched); err == nil {
		t.Fatal("a receipt without history was accepted")
	}
	otherTarget := deliveredFixture(t, receiptValue)
	otherTarget["lastDelivery"] = merge(receiptValue, map[string]any{"targetSessionId": "other"})
	if _, err := parseTaskValue(t, otherTarget); err == nil {
		t.Fatal("a mismatched receipt target was accepted")
	}
	parsed, err := parseTaskValue(t, stored)
	if err != nil {
		t.Fatalf("the seeded row was refused: %v", err)
	}
	if len(parsed.DeliveryHistory.Records) != 0 || parsed.DeliveryHistory.EarlierRecordsUnavailable ||
		parsed.DeliveryHistory.EarlierRecordsPruned {
		t.Fatalf("unexpected empty history %+v", parsed.DeliveryHistory)
	}
}

func TestDomainRestartAcceptsAppendOrderedHistoryDespiteRollback(t *testing.T) {
	receiptValue := validationReceipt(t)
	earlier := merge(receiptValue, map[string]any{
		"scheduledAt": "2026-09-17T00:00:00.000Z", "deliveredAt": "2026-09-18T00:00:00.000Z", "messageId": "earlier",
	})
	value := mustObject(t, validationStored(t))
	value["status"] = StatusEnded
	value["lastDelivery"] = receiptValue
	value["deliveryHistory"] = map[string]any{
		"records":                   []any{earlier, merge(receiptValue, map[string]any{"prompt": "Sent prompt"})},
		"earlierRecordsUnavailable": true, "earlierRecordsPruned": false,
	}
	parsed, err := parseTaskValue(t, value)
	if err != nil {
		t.Fatalf("append-ordered history was refused: %v", err)
	}
	if len(parsed.DeliveryHistory.Records) != 2 || parsed.DeliveryHistory.Records[1].MessageID != "receipt-message" {
		t.Fatalf("unexpected history %+v", parsed.DeliveryHistory)
	}
}

func TestDomainRestartRejectsMalformedPersistedValues(t *testing.T) {
	badRecord := mustObject(t, validationStored(t))
	badRecord["record"] = map[string]any{"id": "invalid"}
	if _, err := parseTaskValue(t, badRecord); err == nil {
		t.Fatal("an incomplete record was accepted")
	}
	badTarget := mustObject(t, validationStored(t))
	badTarget["target"] = map[string]any{"kind": "session", "sessionId": ""}
	if _, err := parseTaskValue(t, badTarget); err == nil {
		t.Fatal("an empty target Session was accepted")
	}
	for _, status := range []any{"completed", nil} {
		value := mustObject(t, validationStored(t))
		value["status"] = status
		if _, err := parseTaskValue(t, value); err == nil {
			t.Fatalf("status %v was accepted", status)
		}
	}
}

// dailyValidationRecord is DSH's `dailyRecord` fixture.
func dailyValidationRecord() map[string]any {
	return map[string]any{
		"id": "daily-validation", "kind": "daily", "title": "Validate daily", "prompt": "Validate daily",
		"time": "08:30:00.125", "timeZone": "Asia/Shanghai", "scheduledAt": "2026-09-16T00:30:00.125Z",
	}
}

// parseRecordValue runs the stored-task schema over a record-only value and
// answers its record (DSH's `ruleSchema`).
func parseRecordValue(t *testing.T, record any) (ScheduleRecord, error) {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"record": record})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ScheduleTaskSchema.Parse(encoded)
	if err != nil {
		return ScheduleRecord{}, err
	}
	task, ok := parsed.(ScheduleTask)
	if !ok {
		t.Fatalf("unexpected parsed type %T", parsed)
	}
	return task.Record, nil
}

func TestDomainRestartAcceptsTheCanonicalStoredDailyRule(t *testing.T) {
	record, err := parseRecordValue(t, dailyValidationRecord())
	if err != nil {
		t.Fatalf("the canonical daily rule was refused: %v", err)
	}
	if record.Time != "08:30:00.125" || record.TimeZone != "Asia/Shanghai" ||
		record.ScheduledAt != "2026-09-16T00:30:00.125Z" {
		t.Fatalf("unexpected record %+v", record)
	}
}

func TestDomainRestartRejectsAStoredDailyRecordMissingAField(t *testing.T) {
	for _, key := range []string{"id", "kind", "title", "prompt", "time", "timeZone", "scheduledAt"} {
		if _, err := parseRecordValue(t, omit(dailyValidationRecord(), key)); err == nil {
			t.Fatalf("a daily record without %q was accepted", key)
		}
	}
}

func TestDomainRestartRejectsMalformedOrExtraDailyFields(t *testing.T) {
	cases := map[string]map[string]any{
		"emptyID":          {"id": ""},
		"paddedID":         {"id": " daily"},
		"emptyTitle":       {"title": ""},
		"untrimmedTitle":   {"title": " untrimmed"},
		"emptyPrompt":      {"prompt": ""},
		"untrimmedPrompt":  {"prompt": " untrimmed"},
		"nullTime":         {"time": nil},
		"numericTime":      {"time": 830},
		"nullZone":         {"timeZone": nil},
		"numericZone":      {"timeZone": 8},
		"noScheduledAt":    {"scheduledAt": nil},
		"offsetScheduled":  {"scheduledAt": "2026-09-16T00:30:00Z"},
		"impossibleDate":   {"scheduledAt": "2026-02-30T00:30:00.125Z"},
		"fiveDigitYear":    {"scheduledAt": "+010000-01-01T00:00:00.000Z"},
		"everySeconds":     {"everySeconds": 300},
		"underscoredZone":  {"time_zone": "Asia/Shanghai"},
		"localCalendarOn":  {"date": "2026-09-16"},
		"nullRecordExtra":  nil,
		"numericScheduled": nil,
	}
	delete(cases, "nullRecordExtra")
	delete(cases, "numericScheduled")
	for name, fields := range cases {
		if _, err := parseRecordValue(t, merge(dailyValidationRecord(), fields)); err == nil {
			t.Fatalf("daily record %q was accepted", name)
		}
	}
}

func TestDomainRestartRejectsANoncanonicalStoredDailyTime(t *testing.T) {
	for _, time := range []string{
		"", "08:30", "8:30:00.125", "08:30:00", "08:30:00.1", "08:30:00.12", "08:30:00.1234",
		"24:00:00.000", "08:60:00.000", "08:30:60.000", "08:30:00.000Z", " 08:30:00.125",
	} {
		if _, err := parseRecordValue(t, merge(dailyValidationRecord(), map[string]any{"time": time})); err == nil {
			t.Fatalf("daily time %q was accepted", time)
		}
	}
}

func TestDomainRestartRejectsAnInvalidStoredDailyZone(t *testing.T) {
	for _, zone := range []string{"", "UTC ", " Asia/Shanghai", "Not/A_Zone", "+08:00", "CST"} {
		if _, err := parseRecordValue(t, merge(dailyValidationRecord(), map[string]any{"timeZone": zone})); err == nil {
			t.Fatalf("daily zone %q was accepted", zone)
		}
	}
}

func TestDomainRestartRejectsAnInvalidDurableTaskOnOpen(t *testing.T) {
	invalid := []map[string]any{
		{},
		// Otherwise-valid record written before titles existed: the domain
		// open rejects the whole table.
		omit(dailyValidationRecord(), "title"),
		merge(dailyValidationRecord(), map[string]any{"time": "24:00:00.000"}),
		merge(dailyValidationRecord(), map[string]any{"timeZone": "Not/A_Zone"}),
		merge(dailyValidationRecord(), map[string]any{"time_zone": "Asia/Shanghai"}),
	}
	for index, invalidRule := range invalid {
		root := t.TempDir()
		ctx := cordis.Root()
		if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		hub, _ := ctx.Get(storage.Key)
		if _, err := hub.Backend.Register("json", storagejson.NewJSONStorageBackend(root)); err != nil {
			t.Fatal(err)
		}
		facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
		first, err := facility.Open(ScheduleDomain)
		if err != nil {
			t.Fatal(err)
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		valid := mustObject(t, boundWithFields(t, "cold", mustDecodeRecord(t, dailyValidationRecord()), nil))
		valid["record"] = invalidRule
		writeUnit(t, filepath.Join(root, "schedule.json"), v2Unit(t, map[string]any{"broken": valid}))
		reopened := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "json"})
		_, err = reopened.Open(ScheduleDomain)
		if err == nil {
			t.Fatalf("case %d was accepted", index)
		}
		var domainErr *storagedomain.DomainError
		if !errors.As(err, &domainErr) || domainErr.Code != storagedomain.CodeInvalidRecord ||
			domainErr.Detail == nil || domainErr.Detail.Key != "broken" {
			t.Fatalf("case %d: unexpected failure %v", index, err)
		}
		_ = ctx.DisposeAll()
	}
}

// mustDecodeRecord decodes one stored record value.
func mustDecodeRecord(t *testing.T, value map[string]any) ScheduleRecord {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	record, err := DecodeScheduleRecord(json.RawMessage(encoded))
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// v2Unit renders one version-2 unit document with the given task rows.
func v2Unit(t *testing.T, rows map[string]any) string {
	t.Helper()
	document := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 2},
		"global": nil,
		"tables": map[string]any{"tasks": rows},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded) + "\n"
}
