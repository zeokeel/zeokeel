// Port of DSH packages/util/time/tests/rrule.spec.ts.

package time

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func rule(body string, start ...string) string {
	s := "DTSTART:20260916T010000Z"
	if len(start) > 0 {
		s = start[0]
	}
	return s + "\nRRULE:" + body
}

func numbers(from, to int) string {
	parts := []string{}
	for v := from; v < to; v++ {
		parts = append(parts, strconv.Itoa(v))
	}
	return strings.Join(parts, ",")
}

var (
	everyMinute = "BYHOUR=" + numbers(0, 24) + ";BYMINUTE=" + numbers(0, 60)
	daily       = rule("FREQ=DAILY")
)

const (
	linesMessage = "rrule must contain one DTSTART line followed by one RRULE line."
	springGap    = "DTSTART;TZID=America/New_York:20260308T023000"
	nowFixture   = "2026-09-16T00:00:00.000Z"
)

func parsedRRule(t *testing.T, value string) *RRule {
	t.Helper()
	result := ParseRRule(value, RRuleParseOptions{})
	if result.Kind != KindAccepted {
		t.Fatalf("%q: %s", value, result.Detail)
	}
	return result.Rule
}

func normalized(t *testing.T, value string) string {
	t.Helper()
	return parsedRRule(t, value).Expression()
}

func first(t *testing.T, value string, at ...int64) string {
	t.Helper()
	after := ms(t, nowFixture)
	if len(at) > 0 {
		after = at[0]
	}
	return next(t, parsedRRule(t, value), after)
}

func after(t *testing.T, value, instant string) string {
	t.Helper()
	return first(t, value, ms(t, instant))
}

func resolveRRule(t *testing.T, value, scheduledAt, acceptedAt string) RecurrenceOccurrence {
	t.Helper()
	if scheduledAt == "" {
		t.Fatal("RRULE fixture has no committed occurrence")
	}
	occurrence, err := parsedRRule(t, value).Resolve(scheduledAt, ms(t, acceptedAt))
	if err != nil {
		t.Fatal(err)
	}
	return occurrence
}

func occurrences(t *testing.T, rrule, instant string, limit int) []string {
	t.Helper()
	var result []string
	for n := after(t, rrule, instant); n != "" && len(result) < limit; n = after(t, rrule, n) {
		result = append(result, n)
	}
	return result
}

func TestRRuleKeepsTrimmedLines(t *testing.T) {
	eq(t, "trimmed", normalized(t, " DTSTART:20260916T010000Z\r\n\n RRULE:FREQ=DAILY \n"), daily)
	eastern := rule("FREQ=DAILY", "DTSTART;TZID=US/Eastern:20260916T010000")
	eq(t, "eastern", normalized(t, eastern), eastern)
	eq(t, "eastern first", first(t, eastern), "2026-09-16T05:00:00.000Z")
}

func TestRRuleNumericBounds(t *testing.T) {
	for _, rrule := range []string{
		rule("FREQ=DAILY;COUNT=1000"),
		rule("FREQ=DAILY;UNTIL=99991231T235959Z"),
		rule("FREQ=DAILY", "DTSTART:01000101T000000Z"),
		rule("FREQ=DAILY;INTERVAL=" + strconv.Itoa(maxSafeInteger)),
		rule("FREQ=YEARLY;BYMONTH=1,12;BYMONTHDAY=-31,31;BYHOUR=0,23;BYMINUTE=0,59;BYSECOND=59"),
		rule("FREQ=YEARLY;BYYEARDAY=-366,366;BYWEEKNO=-53,53;BYDAY=MO"),
		rule("FREQ=YEARLY;BYDAY=MO,TU,WE,TH,FR,SA,SU;BYSETPOS=-366,366"),
	} {
		eq(t, rrule, normalized(t, rrule), rrule)
	}
	eq(t, "53MO", first(t, rule("FREQ=YEARLY;BYDAY=53MO")), "2029-12-31T01:00:00.000Z")
	eq(t, "+5", first(t, rule("FREQ=MONTHLY;BYMONTHDAY=+5")), "2026-10-05T01:00:00.000Z")
	eq(t, "05", first(t, rule("FREQ=MONTHLY;BYMONTHDAY=05")), "2026-10-05T01:00:00.000Z")
}

func TestRRuleRejectsInvalidRules(t *testing.T) {
	const (
		dtstartDate = "DTSTART must be a real calendar date and time in years 0100 through 9999."
		dtstartForm = "DTSTART must use UTC with Z or a local date-time with an explicit TZID."
		fields      = "RRULE fields must be non-empty and unique."
		supported   = "RRULE supports only FREQ, INTERVAL, COUNT, UNTIL, WKST, BYSECOND, BYMINUTE, BYHOUR, BYDAY, BYMONTHDAY, BYYEARDAY, BYWEEKNO, BYMONTH, BYSETPOS."
		freq        = "FREQ must be MINUTELY, HOURLY, DAILY, WEEKLY, MONTHLY, or YEARLY."
		interval    = "INTERVAL must be a positive safe integer."
		count       = "COUNT must be an integer from 1 to 1000; use UNTIL for a longer finite recurrence."
		untilDate   = "UNTIL must be a real calendar date and time in years 0100 through 9999."
		byday       = "BYDAY contains an invalid weekday selector."
		realLocal   = "DTSTART must be a real local date and time in its time zone."
		minutelyBy  = "FREQ=MINUTELY does not support BY rule parts; use FREQ=DAILY or FREQ=WEEKLY with BYHOUR and BYMINUTE."
		hourlyBy    = "FREQ=HOURLY does not support BY rule parts; use FREQ=DAILY or FREQ=WEEKLY with BYHOUR and BYMINUTE."
	)
	for _, c := range [][2]string{
		{"", linesMessage},
		{"RRULE:FREQ=DAILY", linesMessage},
		{"RRULE:FREQ=DAILY\nDTSTART:20260916T010000Z", linesMessage},
		{"DTSTART:20260916T010000Z\nEXDATE:20260917T010000Z", linesMessage},
		{daily + "\n" + daily, linesMessage},
		{rule("FREQ=DAILY", "DTSTART:20260916T010000"), dtstartForm},
		{"DTSTART;VALUE=DATE:20260916\nRRULE:FREQ=DAILY", dtstartForm},
		{rule("FREQ=DAILY", "DTSTART:00991231T000000Z"), dtstartDate},
		{rule("FREQ=DAILY", "DTSTART:20260230T010000Z"), dtstartDate},
		{rule("FREQ=DAILY", "DTSTART;TZID=UTC:20260916T240000"), dtstartDate},
		{rule("FREQ=DAILY", springGap), realLocal},
		{rule("FREQ=DAILY;COUNT=1", springGap), realLocal},
		{rule("NOT_A_RULE"), fields},
		{rule("=DAILY"), fields},
		{rule("FREQ="), fields},
		{rule("FREQ=DAILY;"), fields},
		{rule("FREQ=DAILY;FREQ=WEEKLY"), fields},
		{rule("freq=daily"), supported},
		{rule("FREQ=DAILY;BYEASTER=0"), supported},
		{rule("INTERVAL=2"), "RRULE must contain FREQ."},
		{rule("FREQ=NOTREAL"), freq},
		{rule("FREQ=constructor"), freq},
		{rule("FREQ=DAILY;INTERVAL=0"), interval},
		{rule("FREQ=DAILY;INTERVAL=-1"), interval},
		{rule("FREQ=DAILY;INTERVAL=9007199254740992"), interval},
		{rule("FREQ=DAILY;COUNT=0"), count},
		{rule("FREQ=DAILY;COUNT=1001"), count},
		{rule("FREQ=DAILY;UNTIL=20260917T010000"), "UNTIL must be an absolute UTC date-time ending in Z."},
		{rule("FREQ=DAILY;UNTIL=20260230T010000Z"), untilDate},
		{rule("FREQ=DAILY;UNTIL=00991231T000000Z"), untilDate},
		{rule("FREQ=WEEKLY;WKST=XX"), "WKST must be MO, TU, WE, TH, FR, SA, or SU."},
		{rule("FREQ=DAILY;BYSECOND=-1"), "BYSECOND values must be integers from 0 to 59."},
		{rule("FREQ=DAILY;BYMINUTE=60"), "BYMINUTE values must be integers from 0 to 59."},
		{rule("FREQ=DAILY;BYHOUR=9,"), "BYHOUR values must be integers from 0 to 23."},
		{rule("FREQ=MONTHLY;BYMONTHDAY=0"), "BYMONTHDAY values must be integers from -31 to 31, excluding 0."},
		{rule("FREQ=YEARLY;BYYEARDAY=367"), "BYYEARDAY values must be integers from -366 to 366, excluding 0."},
		{rule("FREQ=YEARLY;BYWEEKNO=+54"), "BYWEEKNO values must be integers from -53 to 53, excluding 0."},
		{rule("FREQ=YEARLY;BYMONTH=13"), "BYMONTH values must be integers from 1 to 12."},
		{rule("FREQ=MONTHLY;BYDAY=MO;BYSETPOS=0"), "BYSETPOS values must be integers from -366 to 366, excluding 0."},
		{rule("FREQ=DAILY;BYHOUR=12,12"), "BYHOUR values must be unique."},
		{rule("FREQ=MONTHLY;BYMONTHDAY=1,+1"), "BYMONTHDAY values must be unique."},
		{rule("FREQ=DAILY;BYDAY=XX"), byday},
		{rule("FREQ=MONTHLY;BYDAY=0MO"), byday},
		{rule("FREQ=YEARLY;BYDAY=54MO"), byday},
		{rule("FREQ=MONTHLY;BYDAY=2TU,+2TU"), "BYDAY values must be unique."},
		{rule("FREQ=DAILY;COUNT=2;UNTIL=20261001T000000Z"), "RRULE must not contain both COUNT and UNTIL."},
		{rule("FREQ=MINUTELY;BYSECOND=0"), minutelyBy},
		{rule("FREQ=HOURLY;BYDAY=MO"), hourlyBy},
		{rule("FREQ=MONTHLY;BYWEEKNO=1"), "BYWEEKNO requires FREQ=YEARLY."},
		{rule("FREQ=DAILY;BYYEARDAY=1"), "BYYEARDAY requires FREQ=YEARLY."},
		{rule("FREQ=WEEKLY;BYMONTHDAY=1"), "BYMONTHDAY requires FREQ=MONTHLY or FREQ=YEARLY."},
		{rule("FREQ=WEEKLY;BYDAY=1MO"), "BYDAY ordinals require FREQ=MONTHLY or FREQ=YEARLY."},
		{rule("FREQ=YEARLY;BYWEEKNO=1;BYDAY=1MO"), "BYDAY ordinals cannot be combined with BYWEEKNO."},
		{rule("FREQ=MONTHLY;BYSETPOS=1"), "BYSETPOS requires another BY rule part."},
		{rule("FREQ=YEARLY;BYDAY=MO;BYSETPOS=" + numbers(1, 33)), "BYSETPOS must contain at most 31 values."},
	} {
		result := ParseRRule(c[0], RRuleParseOptions{})
		if result.Kind != KindRejected || result.Reason != RecurrenceSyntax || result.Detail != c[1] {
			t.Errorf("%q: %+v, want %q", c[0], result, c[1])
		}
	}
}

func TestRRuleRejectsTooFrequent(t *testing.T) {
	const secondly = "FREQ=SECONDLY is not supported; occurrences must be at least 60 seconds apart."
	for _, c := range [][2]string{
		{rule("FREQ=SECONDLY;INTERVAL=300"), secondly},
		{rule("FREQ=SECONDLY;BYSECOND=0"), secondly},
		{rule("FREQ=DAILY;BYSECOND=0,30"), "BYSECOND must contain one value; occurrences must be at least 60 seconds apart."},
		{rule("FREQ=MONTHLY;BYMONTHDAY=" + numbers(1, 9) + ";" + everyMinute),
			"One FREQ period of this RRULE can contain up to 11520 occurrences; the limit is 10080."},
		{rule("FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR,SA,SU;" + everyMinute),
			"One FREQ period of this RRULE can contain up to 44640 occurrences; the limit is 10080."},
	} {
		result := ParseRRule(c[0], RRuleParseOptions{})
		if result.Kind != KindRejected || result.Reason != RecurrenceDensity || result.Detail != c[1] {
			t.Errorf("%q: %+v", c[0], result)
		}
	}
}

func TestRRuleRejectsZone(t *testing.T) {
	for _, start := range []string{"DTSTART;TZID=Not/A_Zone:20260916T010000", "DTSTART;TZID=EST:20260916T010000"} {
		result := ParseRRule(rule("FREQ=DAILY", start), RRuleParseOptions{})
		if result.Kind != KindRejected || result.Reason != RecurrenceTimeZone ||
			result.Detail != "TZID must be UTC or a valid IANA Area/Location name." {
			t.Errorf("%q: %+v", start, result)
		}
	}
}

func TestRRuleSetPositionBounds(t *testing.T) {
	for _, c := range []struct {
		body  string
		bound int
	}{
		{"FREQ=DAILY;BYHOUR=9,17", 2},
		{"FREQ=WEEKLY;BYDAY=MO,WE", 2},
		{"FREQ=MONTHLY;BYDAY=MO", 5},
		{"FREQ=MONTHLY;BYMONTHDAY=1,15;BYDAY=MO", 2},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29,30", 2},
		{"FREQ=YEARLY;BYWEEKNO=1", 9},
		{"FREQ=YEARLY;BYWEEKNO=1;BYDAY=MO", 9},
		{"FREQ=YEARLY;BYYEARDAY=1,2", 2},
		{"FREQ=YEARLY;BYMONTHDAY=1", 12},
		{"FREQ=YEARLY;BYDAY=MO", 53},
		{"FREQ=YEARLY;BYMONTH=1,2;BYDAY=MO", 10},
		{"FREQ=YEARLY;BYMONTH=1;BYYEARDAY=1", 1},
		{"FREQ=YEARLY;BYMONTH=1;BYWEEKNO=1", 9},
		{"FREQ=YEARLY;BYMONTH=1", 1},
		{"FREQ=YEARLY;BYHOUR=1", 1},
	} {
		normalized(t, rule(fmt.Sprintf("%s;BYSETPOS=%d", c.body, c.bound)))
		normalized(t, rule(fmt.Sprintf("%s;BYSETPOS=-%d", c.body, c.bound)))
		result := ParseRRule(rule(fmt.Sprintf("%s;BYSETPOS=%d", c.body, c.bound+1)), RRuleParseOptions{})
		want := fmt.Sprintf("BYSETPOS values must be from 1 to %d or from -%d to -1; one FREQ period of this RRULE contains at most %d occurrences.",
			c.bound, c.bound, c.bound)
		if result.Kind != KindRejected || result.Reason != RecurrenceSyntax || result.Detail != want {
			t.Errorf("%s: %+v", c.body, result)
		}
	}
}

func TestRRuleWeekOfMinutes(t *testing.T) {
	everyMinuteRule := rule("FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR,SA,SU;" + everyMinute)
	eq(t, "weekly", after(t, everyMinuteRule, "2026-09-20T12:34:56.000Z"), "2026-09-20T12:35:00.000Z")
	eq(t, "monthly", first(t, rule("FREQ=MONTHLY;BYMONTHDAY="+numbers(1, 8)+";"+everyMinute)), "2026-10-01T00:00:00.000Z")
	eq(t, "daily", after(t, rule("FREQ=DAILY;"+everyMinute), "2026-09-16T05:06:07.000Z"), "2026-09-16T05:07:00.000Z")
}

func TestRRuleFillsDTSTARTDefaults(t *testing.T) {
	eq(t, "weekly", after(t, rule("FREQ=WEEKLY", "DTSTART:20260916T013000Z"), "2027-03-01T00:00:00.000Z"), "2027-03-03T01:30:00.000Z")
	weekdays := rule("FREQ=WEEKLY;BYDAY=MO,FR")
	eq(t, "fri", after(t, weekdays, "2026-09-16T01:00:00.000Z"), "2026-09-18T01:00:00.000Z")
	eq(t, "mon", after(t, weekdays, "2026-09-18T01:00:00.000Z"), "2026-09-21T01:00:00.000Z")
	monthEnd := rule("FREQ=MONTHLY", "DTSTART:20260131T010000Z")
	eq(t, "month end", first(t, monthEnd), "2026-10-31T01:00:00.000Z")
	eq(t, "march", after(t, monthEnd, "2026-01-31T01:00:00.000Z"), "2026-03-31T01:00:00.000Z")
	eq(t, "leap", first(t, rule("FREQ=YEARLY", "DTSTART:20240229T010000Z")), "2028-02-29T01:00:00.000Z")
	eq(t, "jan jul", first(t, rule("FREQ=YEARLY;BYMONTH=1,7")), "2027-01-16T01:00:00.000Z")
}

func TestRRuleTimesInAscendingOrder(t *testing.T) {
	start := "DTSTART:20260101T000000Z"
	eq(t, "hours", after(t, rule("FREQ=DAILY;BYHOUR=18,9;BYMINUTE=0;BYSECOND=0", start), "2026-01-01T08:00:00.000Z"), "2026-01-01T09:00:00.000Z")
	eq(t, "minutes", after(t, rule("FREQ=DAILY;BYHOUR=9;BYMINUTE=30,10;BYSECOND=0", start), "2026-01-01T09:05:00.000Z"), "2026-01-01T09:10:00.000Z")
}

func TestRRuleIntervalAlignment(t *testing.T) {
	start := "DTSTART;TZID=America/New_York:19970805T090000"
	fromMonday := []string{"1997-08-05T13:00:00.000Z", "1997-08-10T13:00:00.000Z", "1997-08-19T13:00:00.000Z", "1997-08-24T13:00:00.000Z"}
	fromSunday := []string{"1997-08-05T13:00:00.000Z", "1997-08-17T13:00:00.000Z", "1997-08-19T13:00:00.000Z", "1997-08-31T13:00:00.000Z"}
	for weekStart, expected := range map[string][]string{"MO": fromMonday, "SU": fromSunday} {
		body := "FREQ=WEEKLY;INTERVAL=2;BYDAY=TU,SU;WKST=" + weekStart
		if got := occurrences(t, rule(body+";COUNT=4", start), "1997-08-05T12:00:00.000Z", 5); !slices.Equal(got, expected) {
			t.Errorf("%s count: %v", weekStart, got)
		}
		if got := occurrences(t, rule(body, start), "1997-08-05T12:00:00.000Z", 4); !slices.Equal(got, expected) {
			t.Errorf("%s: %v", weekStart, got)
		}
	}
	eq(t, "hourly", after(t, rule("FREQ=HOURLY;INTERVAL=5", "DTSTART;TZID=Asia/Singapore:20260916T090000"), "2026-09-17T00:00:00.000Z"), "2026-09-17T02:00:00.000Z")
	eq(t, "daily", after(t, rule("FREQ=DAILY;INTERVAL=3"), "2026-10-01T00:00:00.000Z"), "2026-10-01T01:00:00.000Z")
	longCycle := rule("FREQ=YEARLY;INTERVAL=401")
	eq(t, "long first", first(t, longCycle), "2026-09-16T01:00:00.000Z")
	eq(t, "long next", after(t, longCycle, "2026-09-16T01:00:00.000Z"), "2427-09-16T01:00:00.000Z")
}

func TestRRuleLargestInterval(t *testing.T) {
	for _, frequency := range []string{"MINUTELY", "HOURLY", "DAILY", "WEEKLY", "MONTHLY", "YEARLY"} {
		once := rule("FREQ=" + frequency + ";INTERVAL=" + strconv.Itoa(maxSafeInteger))
		eq(t, frequency, first(t, once), "2026-09-16T01:00:00.000Z")
		eq(t, frequency+" after", after(t, once, "2026-09-16T01:00:00.000Z"), "")
	}
}

func TestRRuleEnumeratesFromReferencePeriod(t *testing.T) {
	minutely := rule("FREQ=MINUTELY", "DTSTART:01000101T000000Z")
	eq(t, "first", first(t, minutely, ms(t, "2026-10-09T00:00:30.000Z")), "2026-10-09T00:01:00.000Z")
	eq(t, "resolve", resolveRRule(t, minutely, "2026-10-09T00:01:00.000Z", "2026-10-10T00:00:30.000Z"),
		RecurrenceOccurrence{"2026-10-10T00:00:00.000Z", "2026-10-10T00:01:00.000Z"})
	eq(t, "weekly", first(t, rule("FREQ=WEEKLY", "DTSTART:01000101T010000Z")), "2026-09-18T01:00:00.000Z")
}

func TestRRuleSparseCount(t *testing.T) {
	leapMondays := rule("FREQ=YEARLY;COUNT=1000;BYMONTH=2;BYMONTHDAY=29;BYDAY=MO", "DTSTART:01000101T000000Z")
	eq(t, "first", first(t, leapMondays), "2044-02-29T00:00:00.000Z")
	eq(t, "resolve", resolveRRule(t, leapMondays, "2044-02-29T00:00:00.000Z", "2044-03-01T00:00:00.000Z"),
		RecurrenceOccurrence{"2044-02-29T00:00:00.000Z", "2072-02-29T00:00:00.000Z"})
}

func TestRRuleOverlappingSetPositionCountsOnce(t *testing.T) {
	for _, positions := range []string{"2,-3", "-3,2"} {
		counted := rule("FREQ=WEEKLY;BYHOUR=2,3;BYDAY=WE,SA;BYSETPOS="+positions+";COUNT=4", "DTSTART:20260107T020000Z")
		expected := []string{"2026-01-07T03:00:00.000Z", "2026-01-14T03:00:00.000Z", "2026-01-21T03:00:00.000Z", "2026-01-28T03:00:00.000Z"}
		if got := occurrences(t, counted, "2026-01-07T00:00:00.000Z", 5); !slices.Equal(got, expected) {
			t.Errorf("%s: %v", positions, got)
		}
		eq(t, positions, resolveRRule(t, counted, expected[0], "2026-01-21T12:00:00.000Z"), RecurrenceOccurrence{expected[2], expected[3]})
	}
}

func TestRRuleInclusiveUntil(t *testing.T) {
	start := "DTSTART;TZID=Asia/Singapore:20260916T090000"
	until := rule("FREQ=DAILY;UNTIL=20260917T010000Z", start)
	eq(t, "next", after(t, until, "2026-09-16T01:00:00.000Z"), "2026-09-17T01:00:00.000Z")
	eq(t, "end", after(t, until, "2026-09-17T01:00:00.000Z"), "")
	eq(t, "resolve", resolveRRule(t, until, first(t, until), "2026-09-18T01:00:00.000Z"), RecurrenceOccurrence{OccurrenceAt: "2026-09-17T01:00:00.000Z"})
	eq(t, "before", after(t, rule("FREQ=DAILY;UNTIL=20260917T005959Z", start), "2026-09-16T01:00:00.000Z"), "")
}

func TestRRuleNoFutureOccurrence(t *testing.T) {
	for _, rrule := range []string{
		rule("FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=30"),
		rule("FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=30", "DTSTART:01000101T000000Z"),
		rule("FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30"),
		rule("FREQ=YEARLY;BYMONTH=3;BYDAY=2SU;BYHOUR=2;BYMINUTE=30", "DTSTART;TZID=America/New_York:20260307T023000"),
		rule("FREQ=YEARLY;COUNT=5;BYMONTH=3;BYDAY=2SU;BYHOUR=2;BYMINUTE=30", "DTSTART;TZID=America/New_York:20260307T023000"),
		rule("FREQ=DAILY;COUNT=1", "DTSTART:20250916T000100Z"),
	} {
		eq(t, rrule, first(t, rrule), "")
	}
}

func TestRRuleRepeatedWallTime(t *testing.T) {
	fallback := rule("FREQ=DAILY", "DTSTART;TZID=America/New_York:20261101T013000")
	eq(t, "first", first(t, fallback, ms(t, "2026-11-01T00:00:00.000Z")), "2026-11-01T05:30:00.000Z")
	eq(t, "resolve", resolveRRule(t, fallback, "2026-11-01T05:30:00.000Z", "2026-11-01T06:15:00.000Z"),
		RecurrenceOccurrence{"2026-11-01T05:30:00.000Z", "2026-11-02T06:30:00.000Z"})
	quarterHours := rule("FREQ=MINUTELY;INTERVAL=15", "DTSTART;TZID=America/New_York:20261101T000000")
	eq(t, "quarter", first(t, quarterHours, ms(t, "2026-11-01T06:15:00.000Z")), "2026-11-01T07:00:00.000Z")
	for _, saved := range []string{"2026-11-01T05:00:00.000Z", "2026-11-01T05:30:00.000Z", "2026-11-01T05:45:00.000Z"} {
		eq(t, saved, resolveRRule(t, quarterHours, saved, "2026-11-01T06:15:00.000Z"),
			RecurrenceOccurrence{"2026-11-01T05:45:00.000Z", "2026-11-01T07:00:00.000Z"})
	}
}

func TestRRuleSkipsGapWithoutCounting(t *testing.T) {
	counted := rule("FREQ=DAILY;COUNT=3", "DTSTART;TZID=America/New_York:20260307T023000")
	created := first(t, counted, ms(t, "2026-03-07T00:00:00.000Z"))
	eq(t, "created", created, "2026-03-07T07:30:00.000Z")
	eq(t, "gap", resolveRRule(t, counted, created, "2026-03-08T12:00:00.000Z"),
		RecurrenceOccurrence{"2026-03-07T07:30:00.000Z", "2026-03-09T06:30:00.000Z"})
	eq(t, "end", resolveRRule(t, counted, created, "2026-03-10T12:00:00.000Z"), RecurrenceOccurrence{OccurrenceAt: "2026-03-10T06:30:00.000Z"})
	eq(t, "exhausted", after(t, counted, "2026-03-10T06:30:00.000Z"), "")
	endless := rule("FREQ=DAILY", "DTSTART;TZID=America/New_York:20260307T023000")
	for _, acceptedAt := range []string{"2026-03-08T05:00:00.000Z", "2026-03-08T12:00:00.000Z"} {
		eq(t, acceptedAt, resolveRRule(t, endless, created, acceptedAt),
			RecurrenceOccurrence{"2026-03-07T07:30:00.000Z", "2026-03-09T06:30:00.000Z"})
	}
}

func TestRRuleLastFourDigitYear(t *testing.T) {
	for _, body := range []string{"FREQ=DAILY", "FREQ=DAILY;COUNT=3"} {
		lastDay := rule(body, "DTSTART;TZID=America/Los_Angeles:99991230T200000")
		eq(t, body, first(t, lastDay), "9999-12-31T04:00:00.000Z")
		eq(t, body+" resolve", resolveRRule(t, lastDay, "9999-12-31T04:00:00.000Z", "9999-12-31T05:00:00.000Z"),
			RecurrenceOccurrence{OccurrenceAt: "9999-12-31T04:00:00.000Z"})
		eq(t, body+" beyond", first(t, rule(body, "DTSTART;TZID=America/Los_Angeles:99991231T200000")), "")
	}
	ahead := rule("FREQ=DAILY", "DTSTART;TZID=Pacific/Kiritimati:20260916T090000")
	eq(t, "ahead", after(t, ahead, "9999-12-31T12:00:00.000Z"), "")
}

func TestRRuleCommittedOccurrenceAndZone(t *testing.T) {
	eq(t, "sparse", resolveRRule(t, rule("FREQ=YEARLY"), "2026-09-16T01:00:00.000Z", "2026-12-01T00:00:00.000Z"),
		RecurrenceOccurrence{"2026-09-16T01:00:00.000Z", "2027-09-16T01:00:00.000Z"})
	eq(t, "utc", parsedRRule(t, daily).TimeZone(), "UTC")
	eq(t, "eastern", parsedRRule(t, rule("FREQ=DAILY", "DTSTART;TZID=US/Eastern:20260916T010000")).TimeZone(), "America/New_York")
	eq(t, "kept", resolveRRule(t, rule("FREQ=DAILY", "DTSTART:20260916T090000Z"), "2026-09-16T08:00:00.000Z", "2026-09-16T08:30:00.000Z"),
		RecurrenceOccurrence{"2026-09-16T08:00:00.000Z", "2026-09-16T09:00:00.000Z"})
	quarterHours := rule("FREQ=MINUTELY;INTERVAL=15", "DTSTART;TZID=America/New_York:20261101T000000")
	eq(t, "quarter", resolveRRule(t, quarterHours, "2026-11-01T06:15:00.000Z", "2026-11-01T06:20:00.000Z"),
		RecurrenceOccurrence{"2026-11-01T06:15:00.000Z", "2026-11-01T07:00:00.000Z"})
	later := rule("FREQ=DAILY", "DTSTART;TZID=Asia/Singapore:20300916T090000")
	eq(t, "later", resolveRRule(t, later, "2026-09-16T01:00:00.000Z", "2026-09-16T01:00:00.000Z"),
		RecurrenceOccurrence{"2026-09-16T01:00:00.000Z", "2030-09-16T01:00:00.000Z"})
}
