// Port of the remaining cases of DSH packages/schedule/schedule/tests/
// domain.spec.ts: the one-shot and fixed-rate records, title validation, and
// the one-shot reminder framing.

package schedule

import (
	"encoding/json"
	"strings"
	"testing"
)

// rawAt encodes one `at` selector.
func rawAt(t *testing.T, value map[string]any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestAfterRecordUsesTheDelayFromTheCreationSample(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.125Z")
	record, err := CreateAfterScheduleRecord("after", "  Reminder  ", 90, now, "  Reminder  ")
	if err != nil {
		t.Fatal(err)
	}
	if record.Kind != KindAfter || record.Title != "Reminder" || record.Prompt != "Reminder" ||
		record.ScheduledAt != "2026-09-16T00:01:30.125Z" || record.AfterSeconds == nil || *record.AfterSeconds != 90 {
		t.Fatalf("unexpected record: %+v", record)
	}
	for _, seconds := range []float64{0, -1, 1.5} {
		if _, err := CreateAfterScheduleRecord("after", "Prompt", seconds, now, "Title"); err == nil {
			t.Fatalf("delay %v was accepted", seconds)
		}
	}
	if _, err := CreateAfterScheduleRecord("after", " ", 90, now, "Title"); err == nil {
		t.Fatal("an empty prompt was accepted")
	}
}

func TestEveryRecordRequiresTheMinimumInterval(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	record, err := CreateEveryScheduleRecord("every", "Prompt", 300, now, "Every")
	if err != nil {
		t.Fatal(err)
	}
	if record.ScheduledAt != "2026-09-16T00:05:00.000Z" {
		t.Fatalf("unexpected target %q", record.ScheduledAt)
	}
	if _, err := CreateEveryScheduleRecord("every", "Prompt", 59, now, "Every"); err == nil {
		t.Fatal("an interval below the minimum was accepted")
	} else if input, ok := err.(*ScheduleInputError); !ok || input.Code != CodeFrequencyTooHigh {
		t.Fatalf("unexpected failure: %v", err)
	}
	// A fixed-rate decision never enumerates the missed occurrences.
	occurrence, err := ResolveEveryOccurrence(record, mustMillis(t, "2026-09-16T00:17:30.000Z"))
	if err != nil {
		t.Fatal(err)
	}
	if occurrence.OccurrenceAt != "2026-09-16T00:15:00.000Z" || occurrence.NextScheduledAt != "2026-09-16T00:20:00.000Z" {
		t.Fatalf("unexpected occurrence: %+v", occurrence)
	}
	if _, err := ResolveEveryOccurrence(record, mustMillis(t, "2026-09-15T23:59:00.000Z")); err == nil {
		t.Fatal("a decision before the committed target must be refused")
	}
}

func TestAtRecordAcceptsAnOffsetInstantAndALocalCalendar(t *testing.T) {
	now := mustMillis(t, "2026-09-16T00:00:00.000Z")
	offset, err := CreateAtScheduleRecord("at", "Prompt", mustAt(t, "2026-09-16T03:00:00+02:00"), now, "At")
	if err != nil {
		t.Fatal(err)
	}
	if offset.ScheduledAt != "2026-09-16T01:00:00.000Z" {
		t.Fatalf("unexpected offset target %q", offset.ScheduledAt)
	}
	local, err := CreateAtScheduleRecord("at", "Prompt", rawAt(t, map[string]any{
		"date": "2026-09-17", "time": "09:30:00", "time_zone": "Asia/Shanghai",
	}), now, "At")
	if err != nil {
		t.Fatal(err)
	}
	if local.ScheduledAt != "2026-09-17T01:30:00.000Z" {
		t.Fatalf("unexpected local target %q", local.ScheduledAt)
	}
	// A local time inside the New York gap does not exist.
	_, err = CreateAtScheduleRecord("at", "Prompt", rawAt(t, map[string]any{
		"date": "2026-03-08", "time": "02:30:00", "time_zone": "America/New_York",
	}), now, "At")
	if input, ok := err.(*ScheduleInputError); !ok || !strings.Contains(input.Message, "does not exist") {
		t.Fatalf("unexpected failure: %v", err)
	}
	// An unrepresentable or past target is refused.
	if _, err := CreateAtScheduleRecord("at", "Prompt", mustAt(t, "2026-09-15T00:00:00Z"), now, "At"); err == nil {
		t.Fatal("a past target was accepted")
	} else if input, ok := err.(*ScheduleInputError); !ok || input.Code != CodeNotFuture {
		t.Fatalf("unexpected failure: %v", err)
	}
	// A local calendar object with an extra member is refused.
	_, err = CreateAtScheduleRecord("at", "Prompt", rawAt(t, map[string]any{
		"date": "2026-09-17", "time": "09:30:00", "time_zone": "UTC", "extra": true,
	}), now, "At")
	if input, ok := err.(*ScheduleInputError); !ok || input.Code != CodeInvalidRule {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestTitleValidation(t *testing.T) {
	if _, err := ScheduleTitle("   "); err == nil {
		t.Fatal("a blank title was accepted")
	} else if input, ok := err.(*ScheduleInputError); !ok || input.Message != RequiredTitleMessage {
		t.Fatalf("unexpected failure: %v", err)
	}
	long := strings.Repeat("x", MaxTitleLength+1)
	if _, err := ScheduleTitle(long); err == nil {
		t.Fatal("an over-long title was accepted")
	}
	if stored, err := DecodeStoredTitle(" padded"); err == nil {
		t.Fatalf("an unpadded stored title was accepted: %q", stored)
	}
}

func TestReminderFramingEscapesTheDynamicFields(t *testing.T) {
	framing := RenderReminderFraming(`sched"1`, "line\nbreak", "2026-09-16T01:00:00.000Z")
	want := "[\nSCHEDULE REMINDER]"
	_ = want
	lines := strings.Split(framing, "\n")
	if len(lines) != 5 || lines[0] != "[SCHEDULE REMINDER]" ||
		lines[1] != "This is a scheduled message from the user" ||
		lines[2] != `schedule_id_json: "sched\"1"` ||
		lines[3] != "occurrence_at: 2026-09-16T01:00:00.000Z" ||
		lines[4] != `reminder_prompt_json: "line\nbreak"` {
		t.Fatalf("unexpected framing:\n%s", framing)
	}
}

func TestScheduleIDValueIsTheIdentity(t *testing.T) {
	if got := ScheduleIDValue("schedule-1"); got != "schedule-1" {
		t.Fatalf("unexpected identity %q", got)
	}
}

func TestDefaultSessionIDIsStable(t *testing.T) {
	first := DefaultSessionID("retained")
	if first != DefaultSessionID("retained") || !strings.HasPrefix(first, "session-schedule-") {
		t.Fatalf("unexpected reservation %q", first)
	}
	if first == DefaultSessionID("other") {
		t.Fatal("different tasks must reserve different Sessions")
	}
}
