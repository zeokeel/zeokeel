// Port of DSH packages/schedule/schedule/tests/update.spec.ts and the timing
// edit cases of tests/cron.spec.ts.

package schedule

import (
	"encoding/json"
	"strings"
	"testing"
)

// timingOf decodes one timing selector from its wire JSON, keeping the received
// members for the exact-key check.
func timingFromJSON(t *testing.T, value string) ScheduleTiming {
	t.Helper()
	var timing ScheduleTiming
	if err := json.Unmarshal([]byte(value), &timing); err != nil {
		t.Fatalf("decode timing %s: %v", value, err)
	}
	return timing
}

// allTimings are the seven creation selectors of the update spec.
func allTimings(t *testing.T) []ScheduleTiming {
	t.Helper()
	return []ScheduleTiming{
		timingFromJSON(t, `{"kind":"after","after_seconds":61}`),
		timingFromJSON(t, `{"kind":"at","at":"2026-09-17T01:00:00.123Z"}`),
		timingFromJSON(t, `{"kind":"every","every_seconds":300}`),
		timingFromJSON(t, `{"kind":"daily","daily":{"time":"09:00:00.123","time_zone":"UTC"}}`),
		timingFromJSON(t, `{"kind":"weekly","weekly":{"time":"09:00:00.123","time_zone":"UTC","weekdays":[1,5]}}`),
		timingFromJSON(t, `{"kind":"cron","cron":{"expression":"0 9 * * 1-5","time_zone":"UTC"}}`),
		timingFromJSON(t, `{"kind":"rrule","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY"}`),
	}
}

func TestUpdateEditsEveryTimingKindWithoutChangingIdentity(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timings := allTimings(t)
	title, prompt := " New title ", " New prompt "
	for _, from := range timings {
		current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", from, now)
		if err != nil {
			t.Fatalf("create from %q: %v", from.Kind, err)
		}
		for _, to := range timings {
			expected, err := CreateScheduleRecord("unchanged-identity", "New title", "New prompt", to, now)
			if err != nil {
				t.Fatalf("create to %q: %v", to.Kind, err)
			}
			updated, err := UpdateScheduleRecord(current, SchedulePatch{
				Title: &title, Prompt: &prompt, Timing: &to,
			}, now, false)
			if err != nil {
				t.Fatalf("edit %q → %q: %v", from.Kind, to.Kind, err)
			}
			if !sameRecord(updated, expected) {
				t.Fatalf("edit %q → %q: got %+v, want %+v", from.Kind, to.Kind, updated, expected)
			}
		}
	}
}

func TestUpdateRetainsTimingOnADescriptiveEditAfterItsCommittedTarget(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	renamed := "Renamed"
	for _, timing := range allTimings(t) {
		current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateScheduleRecord(current, SchedulePatch{Title: &renamed}, now+86400000, false)
		if err != nil {
			t.Fatalf("%q: %v", timing.Kind, err)
		}
		want := current
		want.Title = "Renamed"
		if !sameRecord(updated, want) {
			t.Fatalf("%q: got %+v, want %+v", timing.Kind, updated, want)
		}
	}
}

func TestUpdateRejectsAnInvalidPatchBeforeChangingAnyRule(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timings := allTimings(t)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timings[2], now)
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	blank := " "
	long := strings.Repeat("x", 121)
	patches := []SchedulePatch{
		{Title: &empty}, {Title: &long}, {Prompt: &empty}, {Prompt: &blank},
	}
	for index, patch := range patches {
		if _, err := UpdateScheduleRecord(current, patch, now, false); err == nil {
			t.Fatalf("invalid patch %d was accepted", index)
		}
	}
	for _, value := range []string{
		`{"kind":"unknown"}`,
		`{"kind":"cron","cron":{"expression":"* * * * *","time_zone":"UTC"},"rrule":"ignored"}`,
	} {
		timing := timingFromJSON(t, value)
		if _, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &timing}, now, false); err == nil {
			t.Fatalf("invalid timing %s was accepted", value)
		}
	}
}

func TestUpdateReArmsAnUnchangedRecurrenceOnlyOnResume(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timings := allTimings(t)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timings[2], now)
	if err != nil {
		t.Fatal(err)
	}
	activating := true
	updated, err := UpdateScheduleRecord(current, SchedulePatch{Active: &activating}, now+86400000, true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ScheduledAt != "2026-09-17T00:05:00.125Z" {
		t.Fatalf("unexpected resumed target %q", updated.ScheduledAt)
	}
}

func TestUpdateRequiresAFutureScheduleToResumeExpiredTiming(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	expired := []ScheduleTiming{
		timingFromJSON(t, `{"kind":"after","after_seconds":61}`),
		timingFromJSON(t, `{"kind":"at","at":"2026-09-17T01:00:00.123Z"}`),
		timingFromJSON(t, `{"kind":"rrule","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY;COUNT=1"}`),
	}
	for _, timing := range expired {
		current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, includeTiming := range []bool{false, true} {
			patch := SchedulePatch{Active: boolPtr(true)}
			unchanged := timing
			if timing.Kind == KindAfter {
				unchanged = mustTimingAt(t, current.ScheduledAt)
			}
			if includeTiming {
				patch.Timing = &unchanged
			}
			_, err := UpdateScheduleRecord(current, patch, now+2*86400000, true)
			input, ok := err.(*ScheduleInputError)
			if !ok || input.Code != CodeNotFuture ||
				input.Message != "This task has no future occurrence. Set a future schedule before resuming it." {
				t.Fatalf("%q (timing supplied: %v): unexpected failure %v", timing.Kind, includeTiming, err)
			}
		}
	}
}

func TestUpdateRetainsExpiredTimingAndAcceptsAFutureReplacement(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	expired := []ScheduleTiming{
		timingFromJSON(t, `{"kind":"after","after_seconds":61}`),
		timingFromJSON(t, `{"kind":"at","at":"2026-09-17T01:00:00.123Z"}`),
		timingFromJSON(t, `{"kind":"rrule","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY;COUNT=1"}`),
	}
	renamed := "Renamed"
	later := now + 2*86400000
	for _, timing := range expired {
		current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateScheduleRecord(current, SchedulePatch{Title: &renamed}, later, false)
		if err != nil {
			t.Fatal(err)
		}
		want := current
		want.Title = "Renamed"
		if !sameRecord(updated, want) {
			t.Fatalf("%q: got %+v, want %+v", timing.Kind, updated, want)
		}
		at := canonicalInstant(later + 60000)
		replacement := mustTimingAt(t, at)
		resumed, err := UpdateScheduleRecord(current, SchedulePatch{Active: boolPtr(true), Timing: &replacement}, later, true)
		if err != nil {
			t.Fatal(err)
		}
		wantReplacement := ScheduleRecord{
			ID: "unchanged-identity", Kind: KindAt, Title: "Title", Prompt: "Prompt", ScheduledAt: at,
		}
		if !sameRecord(resumed, wantReplacement) {
			t.Fatalf("%q: got %+v, want %+v", timing.Kind, resumed, wantReplacement)
		}
	}
}

func TestUpdateKeepsTheCommittedDelayTargetOnNoOpAndPromptOnlyEdits(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timing := timingFromJSON(t, `{"kind":"after","after_seconds":61}`)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
	if err != nil {
		t.Fatal(err)
	}
	later := now + 2*86400000
	padded := " Prompt "
	noop, err := UpdateScheduleRecord(current, SchedulePatch{Prompt: &padded}, later, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(noop, current) {
		t.Fatalf("a padded prompt is a no-op: %+v", noop)
	}
	changed := "New prompt"
	updated, err := UpdateScheduleRecord(current, SchedulePatch{Prompt: &changed}, later, false)
	if err != nil {
		t.Fatal(err)
	}
	want := current
	want.Prompt = "New prompt"
	if !sameRecord(updated, want) || updated.ScheduledAt != current.ScheduledAt {
		t.Fatalf("a prompt-only edit keeps the committed target: %+v", updated)
	}
}

func TestUpdateUsesAnExplicitRelativeDelayAsNewTimingWhenResuming(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timing := timingFromJSON(t, `{"kind":"after","after_seconds":61}`)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
	if err != nil {
		t.Fatal(err)
	}
	later := now + 2*86400000
	updated, err := UpdateScheduleRecord(current, SchedulePatch{Active: boolPtr(true), Timing: &timing}, later, true)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, later)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(updated, expected) {
		t.Fatalf("got %+v, want %+v", updated, expected)
	}
}

func TestUpdateResumesAnExhaustedRRuleWithAFutureReplacement(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timing := timingFromJSON(t, `{"kind":"rrule","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY;COUNT=1"}`)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
	if err != nil {
		t.Fatal(err)
	}
	replacement := timingFromJSON(t,
		`{"kind":"rrule","rrule":"DTSTART:20260920T010000Z\nRRULE:FREQ=DAILY;COUNT=1"}`)
	updated, err := UpdateScheduleRecord(current, SchedulePatch{Active: boolPtr(true), Timing: &replacement}, now+2*86400000, true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Kind != KindRRule || updated.ScheduledAt != "2026-09-20T01:00:00.000Z" {
		t.Fatalf("unexpected resumed record: %+v", updated)
	}
}

func TestUpdateKeepsARuleValidationErrorWhenResuming(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timing := timingFromJSON(t, `{"kind":"rrule","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY;COUNT=1"}`)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timing, now)
	if err != nil {
		t.Fatal(err)
	}
	broken := "RRULE:FREQ=DAILY"
	replacement := ScheduleTiming{Kind: KindRRule, RRule: &broken}
	_, err = UpdateScheduleRecord(current, SchedulePatch{Active: boolPtr(true), Timing: &replacement}, now, true)
	input, ok := err.(*ScheduleInputError)
	if !ok || input.Code != CodeInvalidRule || input.Message != rruleLines {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestUpdateKeepsTheOriginalErrorForAPastReplacement(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	timings := allTimings(t)
	current, err := CreateScheduleRecord("unchanged-identity", "Title", "Prompt", timings[2], now)
	if err != nil {
		t.Fatal(err)
	}
	past := mustTimingAt(t, canonicalInstant(now))
	for _, resume := range []bool{false, true} {
		_, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &past}, now, resume)
		input, ok := err.(*ScheduleInputError)
		if !ok || input.Code != CodeNotFuture ||
			input.Message != "The scheduled time must be strictly in the future." {
			t.Fatalf("resume=%v: unexpected failure %v", resume, err)
		}
	}
}

// Cron timing edits (tests/cron.spec.ts "cron timing edits").

func TestCronTimingEditIsANoOpForAnEquivalentNormalizedRule(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	current, err := CreateCronScheduleRecord("timing", "Keep prompt",
		CronInput{Expression: "0 9 * * 1-5", TimeZone: "US/Eastern"}, now, "Kept name")
	if err != nil {
		t.Fatal(err)
	}
	equivalent := timingFromJSON(t,
		`{"kind":"cron","cron":{"expression":"00 09 * * 5,4,3,2,1","time_zone":"America/New_York"}}`)
	updated, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &equivalent}, now+86400000, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(updated, current) {
		t.Fatalf("an equivalent cron rule must be a no-op: %+v", updated)
	}
	// The stored zone alias behaves the same way.
	aliased := current
	aliased.TimeZone = "US/Eastern"
	updated, err = UpdateScheduleRecord(aliased, SchedulePatch{Timing: &equivalent}, now+86400000, false)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRecord(updated, aliased) {
		t.Fatalf("a stored zone alias must be a no-op: %+v", updated)
	}
}

func TestCronTimingEditReanchorsAChangedRule(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	current, err := CreateCronScheduleRecord("timing", "Keep prompt",
		CronInput{Expression: "0 9 * * 1-5", TimeZone: "US/Eastern"}, now, "Kept name")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ timing, scheduledAt string }{
		{`{"kind":"cron","cron":{"expression":"0 8 * * 2","time_zone":"Asia/Shanghai"}}`, "2026-09-22T00:00:00.000Z"},
		{`{"kind":"cron","cron":{"expression":"0 9 * * 1-5","time_zone":"Asia/Shanghai"}}`, "2026-09-16T01:00:00.000Z"},
		{`{"kind":"cron","cron":{"expression":"30 9 * * 1-5","time_zone":"US/Eastern"}}`, "2026-09-16T13:30:00.000Z"},
	}
	for _, testCase := range cases {
		timing := timingFromJSON(t, testCase.timing)
		updated, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &timing}, now+75000, false)
		if err != nil {
			t.Fatal(err)
		}
		if updated.ScheduledAt != testCase.scheduledAt || updated.Title != "Kept name" || updated.Prompt != "Keep prompt" {
			t.Fatalf("%s: unexpected record %+v", testCase.timing, updated)
		}
	}
}

func TestCronTimingEditConvertsEveryOtherKind(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	from := []ScheduleTiming{
		mustTimingAt(t, "2026-09-16T01:00:00.125Z"),
		timingFromJSON(t, `{"kind":"every","every_seconds":300}`),
		timingFromJSON(t, `{"kind":"daily","daily":{"time":"09:00:00.125","time_zone":"UTC"}}`),
		timingFromJSON(t, `{"kind":"weekly","weekly":{"time":"09:00:00.125","time_zone":"UTC","weekdays":[1]}}`),
	}
	cron := timingFromJSON(t, `{"kind":"cron","cron":{"expression":"0 7 * * 2,5","time_zone":"Asia/Shanghai"}}`)
	expectedCron, err := CreateScheduleRecord("timing", "Keep prompt", "Keep prompt", cron, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, timing := range from {
		current, err := CreateScheduleRecord("timing", "Keep prompt", "Keep prompt", timing, now)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &cron}, now, false)
		if err != nil {
			t.Fatal(err)
		}
		want := expectedCron
		if !sameRecord(updated, want) {
			t.Fatalf("%q → cron: got %+v, want %+v", timing.Kind, updated, want)
		}
	}
	// And a cron record converts into each other kind.
	cronRecord, err := CreateScheduleRecord("timing", "Keep prompt", "Keep prompt", cron, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range allTimings(t)[:3] {
		updated, err := UpdateScheduleRecord(cronRecord, SchedulePatch{Timing: &to}, now, false)
		if err != nil {
			t.Fatalf("cron → %q: %v", to.Kind, err)
		}
		if updated.Kind != to.Kind || updated.Prompt != "Keep prompt" {
			t.Fatalf("cron → %q: unexpected record %+v", to.Kind, updated)
		}
	}
}

func TestCronTimingEditReturnsABoundedInputError(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	current, err := CreateCronScheduleRecord("timing", "Keep prompt",
		CronInput{Expression: "0 9 * * 1-5", TimeZone: "US/Eastern"}, now, "Kept name")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		`{"kind":"cron","cron":{"expression":"0 0 L * *","time_zone":"UTC"}}`,
		`{"kind":"cron","cron":{"expression":"0 0 * * *","time_zone":"+08:00"}}`,
		`{"kind":"cron","cron":{"expression":"0 0 30 2 *","time_zone":"UTC"}}`,
		`{"kind":"cron","cron":{"expression":"0 0 * * *","time_zone":"UTC"},"extra":true}`,
	} {
		timing := timingFromJSON(t, value)
		_, err := UpdateScheduleRecord(current, SchedulePatch{Timing: &timing}, now, false)
		input, ok := err.(*ScheduleInputError)
		if !ok {
			t.Fatalf("%s: want a bounded input error, got %v", value, err)
		}
		switch input.Code {
		case CodeInvalidRule, CodeInvalidTimeZone, CodeTimeOutOfRange:
		default:
			t.Fatalf("%s: unexpected code %q", value, input.Code)
		}
	}
}

// boolPtr takes the address of a boolean.
func boolPtr(value bool) *bool { return &value }

// mustTimingAt builds an `at` timing selector for one instant.
func mustTimingAt(t *testing.T, instant string) ScheduleTiming {
	t.Helper()
	encoded, err := json.Marshal(instant)
	if err != nil {
		t.Fatal(err)
	}
	return timingFromJSON(t, `{"kind":"at","at":`+string(encoded)+`}`)
}
