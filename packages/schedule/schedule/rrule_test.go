// Port of DSH packages/schedule/schedule/tests/rrule.spec.ts.

package schedule

import (
	"strings"
	"testing"
)

// rule joins a DTSTART line and an RRULE body.
func rule(body, start string) string {
	return start + "\nRRULE:" + body
}

const rruleLines = "rrule must contain one DTSTART line followed by one RRULE line."

func rruleAt(t *testing.T, body, at string) ScheduleRecord {
	t.Helper()
	record, err := CreateRRuleScheduleRecord("task", "Task", "Prompt", body, mustMillis(t, at))
	if err != nil {
		t.Fatalf("create rrule record: %v", err)
	}
	return record
}

func TestRRuleNormalizesAuthoredContent(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	normalized, err := NormalizeRRule(" " + daily + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if normalized != daily {
		t.Fatalf("unexpected normalization %q", normalized)
	}
	eastern := rule("FREQ=DAILY", "DTSTART;TZID=US/Eastern:20260916T010000")
	normalized, err = NormalizeRRule(eastern)
	if err != nil {
		t.Fatal(err)
	}
	if normalized != eastern {
		t.Fatalf("unexpected eastern normalization %q", normalized)
	}
	if record := rruleAt(t, eastern, "2026-09-16T00:00:00.000Z"); record.ScheduledAt != "2026-09-16T05:00:00.000Z" {
		t.Fatalf("unexpected eastern target %q", record.ScheduledAt)
	}
	_ = now
}

func TestRRuleMapsSharedParserRejections(t *testing.T) {
	cases := []struct {
		value  string
		expect string
	}{
		{"bad", CodeInvalidRule},
		{rule("FREQ=SECONDLY", "DTSTART:20260916T010000Z"), CodeFrequencyTooHigh},
		{rule("FREQ=DAILY", "DTSTART;TZID=Not/A_Zone:20260916T010000"), CodeInvalidTimeZone},
	}
	for _, testCase := range cases {
		_, err := NormalizeRRule(testCase.value)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != testCase.expect {
			t.Fatalf("value %q: want code %q, got %v", testCase.value, testCase.expect, err)
		}
	}
}

func TestRRuleRefusesAFiniteRuleWithoutAFutureOccurrence(t *testing.T) {
	_, err := CreateRRuleScheduleRecord("task", "Task", "Prompt",
		rule("FREQ=DAILY;COUNT=1", "DTSTART:20250916T010000Z"), mustMillis(t, "2026-09-16T00:00:00.000Z"))
	input, ok := err.(*ScheduleInputError)
	if !ok || input.Code != CodeNotFuture || input.Message != "rrule must contain an occurrence strictly in the future." {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestRRuleStatesAnInstantInTheDTSTARTZone(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	record := rruleAt(t, daily, "2026-09-16T00:00:00.000Z")
	local, err := FormatScheduleLocalTime(record, "2026-09-16T01:02:59.999Z")
	if err != nil {
		t.Fatal(err)
	}
	if local != "2026-09-16T01:02:59+00:00" {
		t.Fatalf("unexpected local time %q", local)
	}
	zoned := record
	zoned.RRule = rule("FREQ=DAILY", "DTSTART;TZID=Asia/Shanghai:20260916T090000")
	local, err = FormatScheduleLocalTime(zoned, "2026-09-16T16:30:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	if local != "2026-09-17T00:30:00+08:00" {
		t.Fatalf("unexpected zoned local time %q", local)
	}
	// The offset distinguishes the two instants of a repeated wall time.
	fallback := record
	fallback.RRule = rule("FREQ=DAILY", "DTSTART;TZID=America/New_York:20261101T013000")
	first, err := FormatScheduleLocalTime(fallback, "2026-11-01T05:30:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	second, err := FormatScheduleLocalTime(fallback, "2026-11-01T06:30:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	if first != "2026-11-01T01:30:00-04:00" || second != "2026-11-01T01:30:00-05:00" {
		t.Fatalf("unexpected overlap local times %q / %q", first, second)
	}
	_ = now
}

func TestRRuleRejectsTheUnsupportedReferenceTime(t *testing.T) {
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	for _, at := range []int64{mustMillis(t, "0000-12-31T23:59:59.999Z"), 253402300800000} {
		_, err := CreateRRuleScheduleRecord("task", "Task", "Prompt", daily, at)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeTimeOutOfRange ||
			input.Message != "The recurrence reference time is outside the supported range." {
			t.Fatalf("want time_out_of_range for at=%d, got %v", at, err)
		}
	}
}

func TestRRuleCreatesATrimmedRecordWithItsFirstOccurrence(t *testing.T) {
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	record, err := CreateRRuleScheduleRecord("task", " Title ", " Prompt ", " "+daily+"\n",
		mustMillis(t, "2026-09-16T00:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	want := ScheduleRecord{
		ID: "task", Kind: KindRRule, Title: "Title", Prompt: "Prompt", RRule: daily,
		ScheduledAt: "2026-09-16T01:00:00.000Z",
	}
	if !sameRecord(record, want) {
		t.Fatalf("unexpected record: %+v", record)
	}
	longest := strings.Repeat("x", 120)
	created, err := CreateRRuleScheduleRecord("long", " "+longest+" ", "Prompt", daily,
		mustMillis(t, "2026-09-16T00:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if created.Title != longest {
		t.Fatalf("a 120-character title must be kept")
	}
}

func TestRRuleRejectsBlankTextAtCreationAndUpdate(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	created := rruleAt(t, daily, "2026-09-16T00:00:00.000Z")
	cases := []struct {
		title, prompt, message string
	}{
		{strings.Repeat("x", 121), "Prompt", "title must be at most 120 characters."},
		{" ", "Prompt", "title is required and must be non-empty after trimming."},
		{"Title", " ", "prompt must be non-empty after trimming."},
	}
	for _, testCase := range cases {
		_, err := CreateRRuleScheduleRecord("task", testCase.title, testCase.prompt, daily, now)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeInvalidPrompt || input.Message != testCase.message {
			t.Fatalf("create with %q/%q: unexpected failure %v", testCase.title, testCase.prompt, err)
		}
		_, err = UpdateRRuleScheduleRecord(created, RRuleChange{Title: &testCase.title, Prompt: &testCase.prompt}, now, false)
		input, ok = err.(*ScheduleInputError)
		if !ok || input.Code != CodeInvalidPrompt || input.Message != testCase.message {
			t.Fatalf("update with %q/%q: unexpected failure %v", testCase.title, testCase.prompt, err)
		}
	}
}

func TestRRuleUpdatesTextWithoutMovingTheCommittedOccurrence(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	created := rruleAt(t, daily, "2026-09-16T00:00:00.000Z")
	title, prompt, body := " Next ", " Next prompt ", " "+daily+"\n"
	renamed, err := UpdateRRuleScheduleRecord(created, RRuleChange{Title: &title, Prompt: &prompt, RRule: &body}, now, false)
	if err != nil {
		t.Fatal(err)
	}
	want := created
	want.Title, want.Prompt = "Next", "Next prompt"
	if !sameRecord(renamed, want) {
		t.Fatalf("unexpected rename: %+v", renamed)
	}
	recomputed, err := UpdateRRuleScheduleRecord(created, RRuleChange{},
		mustMillis(t, "2026-09-16T05:00:00.000Z"), true)
	if err != nil {
		t.Fatal(err)
	}
	if recomputed.ScheduledAt != "2026-09-17T01:00:00.000Z" {
		t.Fatalf("unexpected recomputed target %q", recomputed.ScheduledAt)
	}
	later := rule("FREQ=DAILY;COUNT=1", "DTSTART:20260916T020000Z")
	replaced, err := UpdateRRuleScheduleRecord(created, RRuleChange{RRule: &later}, now, true)
	if err != nil {
		t.Fatal(err)
	}
	wantReplaced := created
	wantReplaced.RRule, wantReplaced.ScheduledAt = later, "2026-09-16T02:00:00.000Z"
	if !sameRecord(replaced, wantReplaced) {
		t.Fatalf("unexpected replacement: %+v", replaced)
	}
	broken := "bad"
	_, err = UpdateRRuleScheduleRecord(created, RRuleChange{RRule: &broken}, now, false)
	input, ok := err.(*ScheduleInputError)
	if !ok || input.Code != CodeInvalidRule || input.Message != rruleLines {
		t.Fatalf("unexpected failure for a malformed rule: %v", err)
	}
}

func TestRRuleRejectsAnIneffectiveSetPositions(t *testing.T) {
	cases := []struct{ body, frequency string }{
		{"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", "DAILY"},
		{"FREQ=WEEKLY;BYDAY=FR;BYSETPOS=2", "WEEKLY"},
		{"FREQ=MONTHLY;BYDAY=-1FR;BYSETPOS=1", "MONTHLY"},
	}
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	created := rruleAt(t, rule("FREQ=DAILY", "DTSTART:20260916T010000Z"), "2026-09-16T00:00:00.000Z")
	for _, testCase := range cases {
		want := `BYSETPOS has no effect because one FREQ=` + testCase.frequency +
			` period of this RRULE contains at most 1 occurrence. ` +
			"BYSETPOS selects among the occurrences of one period; for example, " +
			"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1 selects the last weekday of each month."
		_, err := CreateRRuleScheduleRecord("task", "Title", "Prompt", rule(testCase.body, "DTSTART:20260916T010000Z"), now)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeInvalidRule || input.Message != want {
			t.Fatalf("body %q: unexpected failure %v", testCase.body, err)
		}
		body := rule(testCase.body, "DTSTART:20260916T010000Z")
		_, err = UpdateRRuleScheduleRecord(created, RRuleChange{RRule: &body}, now, true)
		if input, ok := err.(*ScheduleInputError); !ok || input.Message != want {
			t.Fatalf("body %q at update: unexpected failure %v", testCase.body, err)
		}
	}
	accepted := rruleAt(t, rule("FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", "DTSTART:20260916T010000Z"),
		"2026-09-16T00:00:00.000Z")
	if accepted.ScheduledAt != "2026-09-30T01:00:00.000Z" {
		t.Fatalf("unexpected BYSETPOS example target %q", accepted.ScheduledAt)
	}
}

func TestRRuleKeepsLoadingAStoredRuleWhoseSetPositionsHasNoEffect(t *testing.T) {
	weekdays := rule("FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", "DTSTART:20260916T010000Z")
	stored, err := DecodeScheduleRecord(rawObjectOf(t, map[string]any{
		"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": weekdays,
		"scheduledAt": "2026-09-16T01:00:00.000Z",
	}))
	if err != nil {
		t.Fatal(err)
	}
	title := "Next"
	updated, err := UpdateRRuleScheduleRecord(stored, RRuleChange{Title: &title},
		mustMillis(t, "2026-09-16T05:00:00.000Z"), true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "Next" || updated.ScheduledAt != "2026-09-17T01:00:00.000Z" {
		t.Fatalf("unexpected stored update: %+v", updated)
	}
	occurrence, err := ResolveRRuleOccurrence(stored, mustMillis(t, "2026-09-18T12:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != "2026-09-18T01:00:00.000Z" || occurrence.NextScheduledAt != "2026-09-21T01:00:00.000Z" {
		t.Fatalf("unexpected stored occurrence: %+v", occurrence)
	}
}

func TestRRuleResolvesOnlyTheLatestDueOccurrence(t *testing.T) {
	created := rruleAt(t, rule("FREQ=DAILY", "DTSTART:20260916T010000Z"), "2026-09-16T00:00:00.000Z")
	occurrence, err := ResolveRRuleOccurrence(created, mustMillis(t, "2026-09-18T12:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != "2026-09-18T01:00:00.000Z" || occurrence.NextScheduledAt != "2026-09-19T01:00:00.000Z" {
		t.Fatalf("unexpected occurrence: %+v", occurrence)
	}
	single := created
	single.RRule = rule("FREQ=DAILY;COUNT=1", "DTSTART:20260916T010000Z")
	exhausted, err := ResolveRRuleOccurrence(single, mustMillis(t, "2026-09-17T00:00:00.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if exhausted.OccurrenceAt != "2026-09-16T01:00:00.000Z" || exhausted.NextScheduledAt != "" {
		t.Fatalf("unexpected exhausted occurrence: %+v", exhausted)
	}
}

func TestRRuleRejectsTheUnsupportedAdmissionTime(t *testing.T) {
	created := rruleAt(t, rule("FREQ=DAILY", "DTSTART:20260916T010000Z"), "2026-09-16T00:00:00.000Z")
	if _, err := ResolveRRuleOccurrence(created, mustMillis(t, "2026-09-16T00:59:59.999Z")); err == nil {
		t.Fatal("an admission before the committed target must be refused")
	}
	if _, err := ResolveRRuleOccurrence(created, 253402300800000); err == nil {
		t.Fatal("an unsupported admission instant must be refused")
	}
}

func TestRRuleStoredRecordDecoding(t *testing.T) {
	daily := rule("FREQ=DAILY", "DTSTART:20260916T010000Z")
	created := rruleAt(t, daily, "2026-09-16T00:00:00.000Z")
	decoded, err := DecodeScheduleRecord(toRaw(t, created))
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(decoded, created) {
		t.Fatalf("round trip changed the record: %+v", decoded)
	}
	rejected := []map[string]any{
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": daily},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": daily,
			"scheduledAt": created.ScheduledAt, "extra": true},
		{"id": "task", "kind": "rrule", "title": strings.Repeat("x", 121), "prompt": "Prompt", "rrule": daily,
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": " Title", "prompt": "Prompt", "rrule": daily,
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": " Prompt", "rrule": daily,
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": 1.0,
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": "bad",
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": " " + daily,
			"scheduledAt": created.ScheduledAt},
		{"id": " task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": daily,
			"scheduledAt": created.ScheduledAt},
		{"id": "task", "kind": "rrule", "title": "Title", "prompt": "Prompt", "rrule": daily,
			"scheduledAt": "2026-09-16T01:00:00Z"},
	}
	for index, value := range rejected {
		if _, err := DecodeScheduleRecord(rawObjectOf(t, value)); err == nil {
			t.Fatalf("rejected case %d decoded successfully", index)
		} else if log, ok := err.(*ScheduleLogError); !ok || log.ErrorCode() != "corrupt_schedule_log" {
			t.Fatalf("rejected case %d: want corrupt_schedule_log, got %T %v", index, err, err)
		}
	}
}
