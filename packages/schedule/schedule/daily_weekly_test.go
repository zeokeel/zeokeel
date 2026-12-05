// Port of DSH packages/schedule/schedule/tests/daily.spec.ts and
// tests/weekly.spec.ts.

package schedule

import (
	"testing"
)

// dailyRecord builds a daily record the way the spec helper does.
func dailyRecord(t *testing.T, now, clock, timeZone string) ScheduleRecord {
	t.Helper()
	record, err := CreateDailyScheduleRecord("daily", "  Daily reminder  ",
		DailyInput{Time: clock, TimeZone: timeZone}, mustMillis(t, now), "Daily reminder")
	if err != nil {
		t.Fatalf("create daily record (%s, %s, %s): %v", now, clock, timeZone, err)
	}
	return record
}

// weeklyRecord builds a weekly record the way the spec helper does.
func weeklyRecord(t *testing.T, now, clock, timeZone string, weekdays []float64) ScheduleRecord {
	t.Helper()
	record, err := CreateWeeklyScheduleRecord("weekly", "  Weekly reminder  ",
		WeeklyInput{Time: clock, TimeZone: timeZone, Weekdays: numberList(weekdays)},
		mustMillis(t, now), "Weekly reminder")
	if err != nil {
		t.Fatalf("create weekly record (%s, %s, %s, %v): %v", now, clock, timeZone, weekdays, err)
	}
	return record
}

func TestDailySelectsTheStrictlyFutureLocalDate(t *testing.T) {
	cases := []struct{ now, scheduledAt string }{
		{"2026-09-16T14:59:59.999Z", "2026-09-16T15:00:00.000Z"},
		{"2026-09-16T15:00:00.000Z", "2026-09-17T15:00:00.000Z"},
		{"2026-09-16T15:00:00.001Z", "2026-09-17T15:00:00.000Z"},
	}
	for _, testCase := range cases {
		record := dailyRecord(t, testCase.now, "23:00:00", "Asia/Shanghai")
		if record.Kind != KindDaily || record.Title != "Daily reminder" || record.Prompt != "Daily reminder" ||
			record.Time != "23:00:00.000" || record.TimeZone != "Asia/Shanghai" ||
			record.ScheduledAt != testCase.scheduledAt {
			t.Fatalf("unexpected daily record for now=%s: %+v", testCase.now, record)
		}
	}
}

func TestDailyNormalizesFractionalSeconds(t *testing.T) {
	cases := []struct{ clock, normalized string }{
		{"23:00:00.1", "23:00:00.100"},
		{"23:00:00.12", "23:00:00.120"},
		{"23:00:00.123", "23:00:00.123"},
	}
	for _, testCase := range cases {
		record := dailyRecord(t, "2026-09-16T15:00:00.000Z", testCase.clock, "Asia/Shanghai")
		if record.Time != testCase.normalized {
			t.Fatalf("want normalized %q, got %q", testCase.normalized, record.Time)
		}
		want := "2026-09-16T15:00:00." + testCase.normalized[len(testCase.normalized)-3:] + "Z"
		if record.ScheduledAt != want {
			t.Fatalf("want scheduledAt %q, got %q", want, record.ScheduledAt)
		}
		again := dailyRecord(t, record.ScheduledAt, testCase.clock, "Asia/Shanghai")
		if wantNext := "2026-09-17T15:00:00." + testCase.normalized[len(testCase.normalized)-3:] + "Z"; again.ScheduledAt != wantNext {
			t.Fatalf("want next %q, got %q", wantNext, again.ScheduledAt)
		}
	}
}

func TestDailyCanonicalizesCreationAliases(t *testing.T) {
	canonical, err := CanonicalizeTimeZone("US/Eastern")
	if err != nil {
		t.Fatal(err)
	}
	record := dailyRecord(t, "2026-09-16T00:00:00Z", "23:00:00", "US/Eastern")
	if record.TimeZone != canonical {
		t.Fatalf("want zone %q, got %q", canonical, record.TimeZone)
	}
	if record.Kind != KindDaily || record.Time != "23:00:00.000" || record.ScheduledAt != "2026-09-16T03:00:00.000Z" {
		t.Fatalf("unexpected record: %+v", record)
	}
}

func TestDailyKeepsStrictlyFutureLocalDatesAcrossTransitions(t *testing.T) {
	cases := []struct{ now, scheduledAt string }{
		{"2026-03-07T00:00:00Z", "2026-03-07T07:30:00.000Z"},
		{"2026-11-01T04:00:00Z", "2026-11-01T05:30:00.000Z"},
		// A New York 02:30 gap date is skipped.
		{"2026-03-08T05:00:00Z", "2026-03-09T06:30:00.000Z"},
		// Creation between the two instants of an overlap uses the next date.
		{"2026-11-01T06:00:00Z", "2026-11-02T06:30:00.000Z"},
	}
	zones := []string{"America/New_York", "America/New_York", "America/New_York", "America/New_York"}
	clocks := []string{"02:30:00", "01:30:00", "02:30:00", "01:30:00"}
	for index, testCase := range cases {
		record := dailyRecord(t, testCase.now, clocks[index], zones[index])
		if record.ScheduledAt != testCase.scheduledAt {
			t.Fatalf("case %d: want %q, got %q", index, testCase.scheduledAt, record.ScheduledAt)
		}
	}
}

func TestDailySkipsAGapDateAndUsesTheEarlierOverlapOnce(t *testing.T) {
	record := dailyRecord(t, "2026-03-07T00:00:00Z", "02:30:00", "America/New_York")
	if record.ScheduledAt != "2026-03-07T07:30:00.000Z" {
		t.Fatalf("unexpected creation target %q", record.ScheduledAt)
	}
	decision, err := ResolveDailyOccurrence(record, mustMillis(t, record.ScheduledAt))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != record.ScheduledAt || decision.NextScheduledAt != "2026-03-09T06:30:00.000Z" {
		t.Fatalf("unexpected gap decision: %+v", decision)
	}
	decision, err = ResolveDailyOccurrence(record, mustMillis(t, "2026-03-08T12:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != record.ScheduledAt || decision.NextScheduledAt != "2026-03-09T06:30:00.000Z" {
		t.Fatalf("unexpected gap decision after the gap: %+v", decision)
	}

	overlap := dailyRecord(t, "2026-11-01T04:00:00Z", "01:30:00", "America/New_York")
	if overlap.ScheduledAt != "2026-11-01T05:30:00.000Z" {
		t.Fatalf("unexpected overlap creation target %q", overlap.ScheduledAt)
	}
	for _, now := range []string{"2026-11-01T05:30:00Z", "2026-11-01T06:00:00Z", "2026-11-01T06:30:00Z"} {
		decision, err := ResolveDailyOccurrence(overlap, mustMillis(t, now))
		if err != nil {
			t.Fatal(err)
		}
		if decision.OccurrenceAt != overlap.ScheduledAt || decision.NextScheduledAt != "2026-11-02T06:30:00.000Z" {
			t.Fatalf("unexpected overlap decision at %s: %+v", now, decision)
		}
	}
}

func TestDailySelectsOnlyTheLatestDueDateAfterDowntime(t *testing.T) {
	record := dailyRecord(t, "1800-01-01T00:00:00Z", "23:00:00", "Asia/Shanghai")
	decision, err := ResolveDailyOccurrence(record, mustMillis(t, "2026-09-16T14:59:59Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != "2026-09-15T15:00:00.000Z" || decision.NextScheduledAt != "2026-09-16T15:00:00.000Z" {
		t.Fatalf("unexpected latest-only decision: %+v", decision)
	}
	decision, err = ResolveDailyOccurrence(record, mustMillis(t, "2026-09-16T15:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != "2026-09-16T15:00:00.000Z" || decision.NextScheduledAt != "2026-09-17T15:00:00.000Z" {
		t.Fatalf("unexpected due decision: %+v", decision)
	}
}

func TestDailyHonorsAPinnedTarget(t *testing.T) {
	record := dailyRecord(t, "2026-11-01T04:00:00Z", "01:30:00", "America/New_York")
	pinned := record
	pinned.TimeZone = "US/Eastern"
	pinned.ScheduledAt = "2026-11-01T06:30:00.000Z"
	decoded, err := DecodeScheduleRecord(toRaw(t, pinned))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.TimeZone != "US/Eastern" || decoded.ScheduledAt != pinned.ScheduledAt {
		t.Fatalf("unexpected pinned decode: %+v", decoded)
	}
	decision, err := ResolveDailyOccurrence(decoded, mustMillis(t, "2026-11-01T06:45:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != pinned.ScheduledAt || decision.NextScheduledAt != "2026-11-02T06:30:00.000Z" {
		t.Fatalf("unexpected pinned decision: %+v", decision)
	}

	// A same-date occurrence is not sent a second time after a pinned earlier
	// target.
	sameDate := record
	sameDate.ScheduledAt = "2026-09-16T14:00:00.000Z"
	sameDateRecord := dailyRecord(t, "2026-09-16T00:00:00Z", "23:00:00", "Asia/Shanghai")
	sameDateRecord.ScheduledAt = sameDate.ScheduledAt
	decision, err = ResolveDailyOccurrence(sameDateRecord, mustMillis(t, "2026-09-16T14:30:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != sameDateRecord.ScheduledAt || decision.NextScheduledAt != "2026-09-17T15:00:00.000Z" {
		t.Fatalf("unexpected same-date decision: %+v", decision)
	}
}

func TestDailyRejectsADecisionBeforeTheCommittedTarget(t *testing.T) {
	record := dailyRecord(t, "2026-09-16T00:00:00Z", "23:00:00", "Asia/Shanghai")
	if _, err := ResolveDailyOccurrence(record, mustMillis(t, "2026-09-16T14:59:59.999Z")); err == nil {
		t.Fatal("a decision before the committed target must be refused")
	}
	if _, err := ResolveDailyOccurrence(record, 253402300800000); err == nil {
		t.Fatal("an unsupported decision instant must be refused")
	}
}

func TestDailyRecordDecoding(t *testing.T) {
	record := dailyRecord(t, "2026-09-16T00:00:00Z", "23:00:00", "Asia/Shanghai")
	decoded, err := DecodeScheduleRecord(toRaw(t, record))
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(decoded, record) {
		t.Fatalf("round trip changed the record: %+v", decoded)
	}
	// A non-normalized stored time is refused.
	broken := record
	broken.Time = "23:00:00"
	if _, err := DecodeScheduleRecord(toRaw(t, broken)); err == nil {
		t.Fatal("a non-normalized daily time must be refused")
	}
	// A missing stored member is refused.
	missing := map[string]any{
		"id": "daily", "kind": "daily", "title": "T", "prompt": "P",
		"timeZone": "UTC", "scheduledAt": record.ScheduledAt,
	}
	if _, err := DecodeScheduleRecord(rawObjectOf(t, missing)); err == nil {
		t.Fatal("a daily record without its time must be refused")
	}
}

func TestWeeklySelectsTheEarliestSelectedWeekday(t *testing.T) {
	record := weeklyRecord(t, "2026-09-16T00:00:00Z", "09:00:00", "Asia/Shanghai", []float64{3, 1})
	if record.Kind != KindWeekly || record.Title != "Weekly reminder" || record.Time != "09:00:00.000" ||
		record.TimeZone != "Asia/Shanghai" || len(record.Weekdays) != 2 || record.Weekdays[0] != 1 || record.Weekdays[1] != 3 {
		t.Fatalf("unexpected weekly record: %+v", record)
	}
	// 2026-09-16 is a Wednesday; Monday 2026-09-21 09:00 Shanghai is later, so
	// the same Wednesday is the first strictly future selected weekday.
	if record.ScheduledAt != "2026-09-16T01:00:00.000Z" {
		t.Fatalf("unexpected weekly target %q", record.ScheduledAt)
	}
}

func TestWeeklyRejectsRepeatedAndMalformedWeekdaySets(t *testing.T) {
	for _, weekdays := range [][]float64{{2, 2}, {1, 3, 1}, {7, 7, 7}} {
		if _, err := NormalizeWeekdays(numberList(weekdays)); err == nil {
			t.Fatalf("the repeated set %v must be refused", weekdays)
		}
	}
	for _, value := range []any{nil, "1", 1.0, map[string]any{}, []any{}} {
		if _, err := NormalizeWeekdays(value); err == nil {
			t.Fatalf("the non-array set %v must be refused", value)
		}
	}
	for _, weekdays := range [][]float64{{0}, {8}, {1.5}} {
		if _, err := NormalizeWeekdays(numberList(weekdays)); err == nil {
			t.Fatalf("the out-of-range set %v must be refused", weekdays)
		}
	}
}

func TestWeeklySkipsAGapDateAndUsesTheEarlierOverlapOnce(t *testing.T) {
	// 2026-03-08 is a Sunday in the New York gap; the next Sunday is 03-15.
	record := weeklyRecord(t, "2026-03-02T00:00:00Z", "02:30:00", "America/New_York", []float64{7})
	if record.ScheduledAt != "2026-03-15T06:30:00.000Z" {
		t.Fatalf("unexpected gap weekly target %q", record.ScheduledAt)
	}
	// A weekly Wednesday 01:30 in the 2026-11-01 overlap (a Sunday) is
	// unaffected; the earlier instant of the overlap is used.
	overlap := weeklyRecord(t, "2026-10-28T00:00:00Z", "01:30:00", "America/New_York", []float64{7})
	if overlap.ScheduledAt != "2026-11-01T05:30:00.000Z" {
		t.Fatalf("unexpected overlap weekly target %q", overlap.ScheduledAt)
	}
	decision, err := ResolveWeeklyOccurrence(overlap, mustMillis(t, "2026-11-01T06:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != overlap.ScheduledAt || decision.NextScheduledAt != "2026-11-08T06:30:00.000Z" {
		t.Fatalf("unexpected overlap weekly decision: %+v", decision)
	}
}

func TestWeeklySelectsOnlyTheLatestDueWeekday(t *testing.T) {
	record := weeklyRecord(t, "1990-01-01T00:00:00Z", "09:00:00", "UTC", []float64{1})
	decision, err := ResolveWeeklyOccurrence(record, mustMillis(t, "2026-09-16T12:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.OccurrenceAt != "2026-09-14T09:00:00.000Z" || decision.NextScheduledAt != "2026-09-21T09:00:00.000Z" {
		t.Fatalf("unexpected latest-only weekly decision: %+v", decision)
	}
}

func TestWeeklyRecordDecoding(t *testing.T) {
	record := weeklyRecord(t, "2026-09-16T00:00:00Z", "09:00:01", "UTC", []float64{1, 5})
	decoded, err := DecodeScheduleRecord(toRaw(t, record))
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(decoded, record) {
		t.Fatalf("round trip changed the record: %+v", decoded)
	}
	broken := record
	broken.Weekdays = []float64{5, 1}
	if _, err := DecodeScheduleRecord(toRaw(t, broken)); err == nil {
		t.Fatal("an unsorted stored weekday set must be refused")
	}
	if _, err := DecodeScheduleRecord(rawObjectOf(t, map[string]any{
		"id": "w", "kind": "weekly", "title": "T", "prompt": "P", "time": "09:00:00.000",
		"timeZone": "UTC", "weekdays": []any{}, "scheduledAt": record.ScheduledAt,
	})); err == nil {
		t.Fatal("an empty stored weekday set must be refused")
	}
}
