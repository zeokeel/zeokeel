// Port of DSH packages/schedule/schedule/tests/cron.spec.ts plus the timing
// creation/decision cases of tests/domain.spec.ts that exercise the Cron
// evaluator.

package schedule

import (
	"reflect"
	"testing"
	stdtime "time"
)

func mustMillis(t *testing.T, value string) int64 {
	t.Helper()
	parsed, ok := parseInstantMillis(value)
	if !ok {
		t.Fatalf("instant %q is not parseable", value)
	}
	return parsed
}

// cronRecord builds one cron record the way the spec helper does.
func cronRecord(t *testing.T, now, expression, timeZone string) ScheduleRecord {
	t.Helper()
	record, err := CreateCronScheduleRecord("cron", "Cron reminder",
		CronInput{Expression: expression, TimeZone: timeZone}, mustMillis(t, now), "Cron reminder")
	if err != nil {
		t.Fatalf("create cron record: %v", err)
	}
	return record
}

func TestCronSelectorNormalizationWithoutATarget(t *testing.T) {
	parsed, err := ParseCronInput(CronInput{Expression: "*/15 9-17 * * 1-5", TimeZone: "Asia/Shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Expression != "*/15 9-17 * * 1-5" || parsed.TimeZone != "Asia/Shanghai" {
		t.Fatalf("unexpected normalization: %+v", parsed)
	}
	canonical, err := CanonicalizeTimeZone("US/Eastern")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = ParseCronInput(CronInput{Expression: "00 09 * * 7", TimeZone: "US/Eastern"})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Expression != "0 9 * * 0" || parsed.TimeZone != canonical {
		t.Fatalf("unexpected normalization: %+v (want zone %q)", parsed, canonical)
	}
}

func TestCronSelectorRejectsMalformedInput(t *testing.T) {
	cases := []struct {
		name   string
		input  CronInput
		expect string
	}{
		{"missing expression", CronInput{TimeZone: "UTC"}, CodeInvalidRule},
		{"unsupported field", CronInput{Expression: "0 0 L * *", TimeZone: "UTC"}, CodeInvalidRule},
		{"offset zone", CronInput{Expression: "0 0 * * *", TimeZone: "+08:00"}, CodeInvalidTimeZone},
		{"unknown zone", CronInput{Expression: "0 0 * * *", TimeZone: "Unknown/Zone"}, CodeInvalidTimeZone},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := ParseCronInput(testCase.input)
			input, ok := err.(*ScheduleInputError)
			if !ok || input.Code != testCase.expect {
				t.Fatalf("want code %q, got %v", testCase.expect, err)
			}
		})
	}
}

func TestCronChoosesTheFirstStrictlyFutureMinute(t *testing.T) {
	record := cronRecord(t, "2026-09-16T00:00:00Z", "30 9 * * *", "Asia/Shanghai")
	if record.Kind != KindCron || record.Title != "Cron reminder" || record.Prompt != "Cron reminder" ||
		record.Expression != "30 9 * * *" || record.TimeZone != "Asia/Shanghai" ||
		record.ScheduledAt != "2026-09-16T01:30:00.000Z" {
		t.Fatalf("unexpected record: %+v", record)
	}
}

func TestCronRejectsDecisionsBeforeTheCommittedTarget(t *testing.T) {
	record := cronRecord(t, "2026-09-16T00:00:00Z", "0 9 * * *", "UTC")
	if _, err := ResolveCronOccurrence(record, mustMillis(t, record.ScheduledAt)); err != nil {
		t.Fatalf("the committed target itself is due: %v", err)
	}
	if _, err := ResolveCronOccurrence(record, mustMillis(t, record.ScheduledAt)-1); err == nil {
		t.Fatal("a decision before the committed target must be refused")
	}
}

func TestCronRejectsAnImpossibleScheduleAndUnsupportedCreationInstant(t *testing.T) {
	if _, err := CreateCronScheduleRecord("cron", "Reminder",
		CronInput{Expression: "0 0 30 2 *", TimeZone: "UTC"}, mustMillis(t, "2026-01-01T00:00:00Z"), "Reminder"); err == nil {
		t.Fatal("an impossible schedule must be refused")
	}
	// DSH also lists NaN and 0.5 here; Go's int64 epoch makes them
	// unrepresentable (packages/util/time deviation 1), so only the
	// out-of-range instants remain.
	for _, now := range []int64{mustMillis(t, "0000-12-31T23:59:59.999Z"), 253402300800000} {
		_, err := CreateCronScheduleRecord("bad", "Reminder",
			CronInput{Expression: "0 0 * * *", TimeZone: "UTC"}, now, "Reminder")
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeTimeOutOfRange {
			t.Fatalf("want time_out_of_range for now=%d, got %v", now, err)
		}
	}
}

func TestCronRejectsEmptyPromptsAndLongTitles(t *testing.T) {
	if _, err := CreateCronScheduleRecord("bad", " ",
		CronInput{Expression: "0 0 * * *", TimeZone: "UTC"}, 0, "Title"); err == nil {
		t.Fatal("an empty prompt must be refused")
	}
	long := make([]rune, 121)
	for index := range long {
		long[index] = 'x'
	}
	if _, err := CreateCronScheduleRecord("bad", "Reminder",
		CronInput{Expression: "0 0 * * *", TimeZone: "UTC"}, 0, string(long)); err == nil {
		t.Fatal("an over-long title must be refused")
	}
}

func TestCronRecordDecoding(t *testing.T) {
	record := cronRecord(t, "2026-09-15T00:00:00Z", "*/15 9-17 * * 1-5", "Asia/Shanghai")
	decoded, err := DecodeScheduleRecord(toRaw(t, record))
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(decoded, record) {
		t.Fatalf("round trip changed the record: %+v", decoded)
	}
	// A stored zone alias is preserved without recomputing the target.
	aliased := record
	aliased.TimeZone = "US/Eastern"
	decoded, err = DecodeScheduleRecord(toRaw(t, aliased))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.TimeZone != "US/Eastern" || decoded.ScheduledAt != record.ScheduledAt {
		t.Fatalf("unexpected alias decode: %+v", decoded)
	}
	if _, err := DecodeScheduleRecord(rawObjectOf(t, map[string]any{
		"id": "c", "kind": "cron", "title": "T", "prompt": "P",
		"expression": "00 09 * * 1-5", "timeZone": "UTC", "scheduledAt": record.ScheduledAt,
	})); err == nil {
		t.Fatal("a non-canonical stored expression must be refused")
	}
}

func TestCronSharesRecurringSelectionAndBatchFraming(t *testing.T) {
	record := cronRecord(t, "2026-09-15T00:00:00Z", "*/15 9-17 * * 1-5", "Asia/Shanghai")
	every, err := CreateEveryScheduleRecord("every", "Every", 300, mustMillis(t, "2026-09-15T00:00:00Z"), "Every")
	if err != nil {
		t.Fatal(err)
	}
	once, err := CreateAtScheduleRecord("at", "Once", mustAt(t, "2026-09-15T01:00:00Z"),
		mustMillis(t, "2026-09-15T00:00:00Z"), "Once")
	if err != nil {
		t.Fatal(err)
	}
	if !record.IsRecurring() || !every.IsRecurring() || once.IsRecurring() {
		t.Fatal("recurring classification is wrong")
	}
	direct, err := ResolveCronOccurrence(record, mustMillis(t, record.ScheduledAt))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := ResolveRecurringOccurrence(record, mustMillis(t, record.ScheduledAt))
	if err != nil {
		t.Fatal(err)
	}
	if direct.OccurrenceAt != shared.OccurrenceAt || direct.NextScheduledAt != shared.NextScheduledAt {
		t.Fatalf("shared selection differs: %+v vs %+v", direct, shared)
	}
	framing := RenderRecurringReminderBatchFraming([]ReminderFramingEntry{
		{ID: "cron", Prompt: "Cron reminder", OccurrenceAt: record.ScheduledAt},
	})
	want := "[SCHEDULE REMINDER BATCH]\nThis is a scheduled message from the user\n" +
		`reminders_json: [{"schedule_id":"cron","occurrence_at":"` + record.ScheduledAt + `","reminder_prompt":"Cron reminder"}]`
	if framing != want {
		t.Fatalf("unexpected batch framing:\n%s", framing)
	}
}

// mustAt encodes one explicit-offset `at` selector.
func mustAt(t *testing.T, value string) []byte {
	t.Helper()
	encoded, err := encodeJSON(value), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(encoded)
}

// toRaw encodes a value as the untrusted durable JSON a decoder receives.
func toRaw(t *testing.T, value any) any {
	t.Helper()
	encoded, err := marshalValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// rawObjectOf encodes a map as raw JSON.
func rawObjectOf(t *testing.T, value map[string]any) any {
	t.Helper()
	encoded, err := marshalValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// instantAt parses one instant and reports it as a time for diagnostics.
func instantAt(t *testing.T, value string) stdtime.Time {
	t.Helper()
	parsed, err := stdtime.Parse(stdtime.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// sameRecord is deep equality of two records (DSH isDeepStrictEqual).
func sameRecord(left, right ScheduleRecord) bool { return reflect.DeepEqual(left, right) }
