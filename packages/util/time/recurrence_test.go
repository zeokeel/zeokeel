// Port of DSH packages/util/time/tests/recurrence.spec.ts.

package time

import (
	"errors"
	"slices"
	"testing"
)

func TestParseRecurrencePreservesUnexpectedFailures(t *testing.T) {
	failure := errors.New("parser failed")
	defer func() {
		if recovered := recover(); recovered != failure {
			t.Fatalf("recovered %v", recovered)
		}
	}()
	parseRecurrence(func() int { panic(failure) })
	t.Fatal("unexpected failure was contained")
}

func TestCronAndRRuleStayDistinct(t *testing.T) {
	cron := parsedCron(t, "0 9 1 * 1", "UTC")
	rrule := parsedRRule(t, "DTSTART:20261001T090000Z\nRRULE:FREQ=MONTHLY")
	eq(t, "expression", cron.Expression(), "0 9 1 * 1")
	eq(t, "zone", cron.TimeZone(), "UTC")
	fields := cron.Fields()
	if !slices.Equal(fields.DaysOfMonth, []int{1}) || !slices.Equal(fields.DaysOfWeek, []int{1}) || fields.DayOfMonthStar {
		t.Fatalf("fields %+v", fields)
	}
	fields.Minutes[0] = 42 // a copy: the rule stays immutable
	eq(t, "immutable", cron.Fields().Minutes[0], 0)
	eq(t, "rrule", rrule.Expression(), "DTSTART:20261001T090000Z\nRRULE:FREQ=MONTHLY")
	at := ms(t, "2026-10-02T00:00:00Z")
	eq(t, "cron next", next(t, cron, at), "2026-10-05T09:00:00.000Z")
	eq(t, "rrule next", next(t, rrule, at), "2026-11-01T09:00:00.000Z")
}

func TestCronDiscontinuousMinutes(t *testing.T) {
	rule := parsedCron(t, "8,0,1,4,7 9 * * *", "UTC")
	eq(t, "expression", rule.Expression(), "0-1,4,7-8 9 * * *")
	if !slices.Equal(rule.Fields().Minutes, []int{0, 1, 4, 7, 8}) {
		t.Fatalf("minutes %v", rule.Fields().Minutes)
	}
	eq(t, "next", next(t, rule, ms(t, "2026-10-01T09:04:00.001Z")), "2026-10-01T09:07:00.000Z")
	occurrence, err := rule.Resolve("2026-10-01T09:00:00.000Z", ms(t, "2026-10-01T09:08:00.001Z"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "resolve", occurrence, RecurrenceOccurrence{"2026-10-01T09:08:00.000Z", "2026-10-02T09:00:00.000Z"})
}

type recurrenceRule interface {
	nexter
	Resolve(scheduledAt string, acceptedAt int64) (RecurrenceOccurrence, error)
}

func bothRules(t *testing.T, cron, zone, rrule string) []recurrenceRule {
	return []recurrenceRule{parsedCron(t, cron, zone), parsedRRule(t, rrule)}
}

func TestRecurrenceSkipsMissingLocalTime(t *testing.T) {
	for _, rule := range bothRules(t, "30 2 * * *", "America/New_York", "DTSTART;TZID=America/New_York:20260307T023000\nRRULE:FREQ=DAILY") {
		eq(t, "gap", next(t, rule, ms(t, "2026-03-08T00:00:00Z")), "2026-03-09T06:30:00.000Z")
	}
}

func TestRecurrenceDoesNotRepeatOverlap(t *testing.T) {
	for _, rule := range bothRules(t, "0 1 * * *", "America/New_York", "DTSTART;TZID=America/New_York:20261031T010000\nRRULE:FREQ=DAILY") {
		eq(t, "overlap", next(t, rule, ms(t, "2026-11-01T05:30:00Z")), "2026-11-02T06:00:00.000Z")
	}
}

func TestRecurrenceCoalescesMissedOccurrences(t *testing.T) {
	var rangeError *RangeError
	for _, rule := range bothRules(t, "* * * * *", "UTC", "DTSTART:20260101T000000Z\nRRULE:FREQ=MINUTELY") {
		occurrence, err := rule.Resolve("2026-01-01T00:00:00.000Z", ms(t, "2026-10-01T01:02:03Z"))
		if err != nil {
			t.Fatal(err)
		}
		eq(t, "coalesced", occurrence, RecurrenceOccurrence{"2026-10-01T01:02:00.000Z", "2026-10-01T01:03:00.000Z"})
		for _, after := range []int64{MinFourDigitYearMS - 1, MaxFourDigitYearMS + 1} {
			if _, _, err := rule.Next(after); !errors.As(err, &rangeError) {
				t.Fatalf("next(%d): %v", after, err)
			}
		}
		if _, err := rule.Resolve("2026-01-01T00:00:00.000Z", 0); !errors.As(err, &rangeError) {
			t.Fatalf("resolve before target: %v", err)
		}
	}
}

func TestRecurrenceRefusesNonCanonicalLowerBound(t *testing.T) {
	var rangeError *RangeError
	for _, rule := range bothRules(t, "* * * * *", "UTC", "DTSTART:20260101T000000Z\nRRULE:FREQ=MINUTELY") {
		decision := ms(t, "2026-03-03T00:00:00.000Z")
		for _, scheduledAt := range []string{
			"2026-02-30T00:00:00.000Z", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00.0000Z", "2026-01-01T08:00:00.000+08:00",
			"2026-01-01", "0000-01-01T00:00:00.000Z", "not-an-instant",
		} {
			if _, err := rule.Resolve(scheduledAt, decision); !errors.As(err, &rangeError) {
				t.Fatalf("%s: %v", scheduledAt, err)
			}
		}
	}
}

func TestRecurrenceRejectionsCarryNoCode(t *testing.T) {
	for _, c := range []struct {
		reason, got RecurrenceRejection
	}{
		{got: ParseCron("* * * * * *", "UTC").Reason, reason: RecurrenceSyntax},
		{got: ParseCron("* * * * *", "Not/A_Zone").Reason, reason: RecurrenceTimeZone},
		{got: ParseRRule("RRULE:FREQ=DAILY", RRuleParseOptions{}).Reason, reason: RecurrenceSyntax},
		{got: ParseRRule("DTSTART:20260916T000000Z\nRRULE:FREQ=SECONDLY", RRuleParseOptions{}).Reason, reason: RecurrenceDensity},
		{got: ParseRRule("DTSTART:20260916T000000Z\nRRULE:FREQ=DAILY;BYSECOND=0,30", RRuleParseOptions{}).Reason, reason: RecurrenceDensity},
	} {
		eq(t, string(c.reason), c.got, c.reason)
	}
}

func TestRRuleStricterAuthoringProfile(t *testing.T) {
	text := "DTSTART:20260916T090000Z\nRRULE:FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1"
	eq(t, "default", ParseRRule(text, RRuleParseOptions{}).Kind, KindAccepted)
	strict := ParseRRule(text, RRuleParseOptions{RejectIneffectiveSetPositions: true})
	eq(t, "strict", strict.Kind, KindRejected)
	eq(t, "strict reason", strict.Reason, RecurrenceSyntax)
}
