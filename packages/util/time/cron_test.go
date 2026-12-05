// Port of DSH packages/util/time/tests/cron.spec.ts.

package time

import (
	"regexp"
	"strings"
	"testing"
)

func parsedCron(t *testing.T, expression, zone string) *Cron {
	t.Helper()
	result := ParseCron(expression, zone)
	if result.Kind != KindAccepted {
		t.Fatalf("%q: %s", expression, result.Detail)
	}
	return result.Rule
}

func canonicalCron(t *testing.T, expression string) string {
	t.Helper()
	return parsedCron(t, expression, "UTC").Expression()
}

type cronRecord struct {
	rule        *Cron
	scheduledAt string
}

func cronReference(t *testing.T, now, expression, zone string) cronRecord {
	t.Helper()
	rule := parsedCron(t, expression, zone)
	scheduledAt := next(t, rule, ms(t, now))
	if scheduledAt == "" {
		t.Fatal("Cron fixture has no future occurrence")
	}
	return cronRecord{rule, scheduledAt}
}

func (r cronRecord) decision(t *testing.T, now string) RecurrenceOccurrence {
	t.Helper()
	occurrence, err := r.rule.Resolve(r.scheduledAt, ms(t, now))
	if err != nil {
		t.Fatal(err)
	}
	return occurrence
}

func TestCronDSTFallBackKeepsRepeatedHour(t *testing.T) {
	record := cronReference(t, "2026-10-25T05:45:00.000Z", "45 1 * * 0", "America/New_York")
	eq(t, "occurrence", record.decision(t, "2026-11-01T06:30:00.000Z").OccurrenceAt, "2026-11-01T05:45:00.000Z")
}

func TestCronDueLocalDateAfterUTCDecisionDate(t *testing.T) {
	zone := "Pacific/Kiritimati"
	decision := ms(t, "2026-01-01T11:00:00.000Z")
	record := cronReference(t, "2025-12-31T00:00:00.000Z", "30 0 * * *", zone)
	occurrence, err := record.rule.Resolve(record.scheduledAt, decision)
	if err != nil {
		t.Fatal(err)
	}
	resolved := ms(t, occurrence.OccurrenceAt)
	eq(t, "resolved", resolved, ms(t, "2026-01-01T10:30:00.000Z"))
	loc, _ := loadLocation(zone)
	scanned := int64(-1)
	for at := decision - 4*86_400_000; at <= decision; at += 60_000 {
		wall := at + offsetMillis(loc, at)
		if floorMod(wall, msPerDay) == 30*msPerMinute {
			scanned = at
		}
	}
	eq(t, "scanned", resolved, scanned)
	if resolved == decision {
		t.Fatal("resolved the decision itself")
	}
	bounded, _ := resolveWall(loc, floorDiv(decision, msPerDay)*msPerDay+30*msPerMinute)
	if bounded >= resolved || bounded > decision {
		t.Fatalf("bounded %d", bounded)
	}
}

func TestCronCanonicalization(t *testing.T) {
	for _, c := range [][2]string{
		{"0 0 * * *", "0 0 * * *"},
		{"*/15 9-17 * * 1-5", "*/15 9-17 * * 1-5"},
		{"30,10,20 * * * *", "10-30/10 * * * *"},
		{"1,2,5 0 * * *", "1-2,5 0 * * *"},
		{"20,30,10 * * * *", "10-30/10 * * * *"},
		{"0,0,30 * * * *", "0-30/30 * * * *"},
		{"*/1 * * * *", "* * * * *"},
		{"0 0 */2 * *", "0 0 */2 * *"},
		{"0-59/1 0 * * *", "0-59 0 * * *"},
		{"0-59 0-23 1-31 1-12 0-7", "0-59 0-23 1-31 1-12 0-6"},
		{"0 0 * * 0", "0 0 * * 0"},
		{"0 0 * * 7", "0 0 * * 0"},
		{"0 0 * * 1-2,3-4", "0 0 * * 1-4"},
		{"0 0 * * 5-7", "0 0 * * 0,5-6"},
		{"1,3,5 * * * *", "1-5/2 * * * *"},
		{"1-5/2 * * * *", "1-5/2 * * * *"},
		{"00 09 * * 5,4,3,2,1", "0 9 * * 1-5"},
		{"0 0 1-15/2 * *", "0 0 1-15/2 * *"},
		{"0 0 * * */7", "0 0 * * */7"},
		{"0 0 * * */3", "0 0 * * */3"},
		{"0 9 1-31 * */7", "0 9 1-31 * */7"},
		{"0 9 * * */7", "0 9 * * */7"},
		{"0 9 * * */2", "0 9 * * */2"},
		{"0 9 */31 * 1", "0 9 */31 * 1"},
		{"0 9 */2 * 1", "0 9 */2 * 1"},
		{"0 9 */2,4 * *", "0 9 */2,4 * *"},
		{"0 9 1-31/2 * 1", "0 9 1-31/2 * 1"},
		{"0 9 * * 1", "0 9 * * 1"},
		{"* * * * *", "* * * * *"},
	} {
		eq(t, c[0], canonicalCron(t, c[0]), c[1])
		eq(t, c[1], canonicalCron(t, c[1]), c[1])
	}
	eq(t, "star", canonicalCron(t, "*,5 0 * * *"), "* 0 * * *")
	eq(t, "list star", canonicalCron(t, "5,* 0 * * *"), "0-59 0 * * *")
}

func TestCronCanonicalStarFlagsAndIdempotence(t *testing.T) {
	for _, expression := range []string{
		"0 9 1-31 * */7", "0 9 */31 * 1", "0 9 */2 * 1", "0 9 * * */7", "0 9 * * 1", "*/1 * * * *",
		"0 9 */2,4 * *", "0 9 1-31/2 * 1", "0 9 * * */2", "0 9 */30 * *", "0,0,30 * * * *",
	} {
		canonical := canonicalCron(t, expression)
		eq(t, expression, canonicalCron(t, canonical), canonical)
		fields, canonicalFields := strings.Split(expression, " "), strings.Split(canonical, " ")
		for index, field := range fields {
			eq(t, expression, strings.HasPrefix(canonicalFields[index], "*"), strings.HasPrefix(field, "*"))
		}
	}
}

func TestCronResolvesLikeItsCanonicalSpelling(t *testing.T) {
	for _, expression := range []string{
		"0 9 1-31 * */7", "0 9 */31 * 1", "0 9 */2 * 1", "0 9 * * */7", "0 9 * * 1",
		"0 9 */2,4 * *", "0 9 1-31/2 * 1", "0 9 * * */2", "0 0 1-31 * 5",
	} {
		canonical := canonicalCron(t, expression)
		for _, floor := range []string{"2026-09-02T00:00:00Z", "2026-09-13T00:00:00Z", "2026-09-20T00:00:00Z"} {
			record := cronReference(t, floor, expression, "UTC")
			stored := cronRecord{parsedCron(t, canonical, "UTC"), record.scheduledAt}
			later := isoString(max(ms(t, floor)+86_400_000, ms(t, record.scheduledAt)+1))
			eq(t, expression+" "+floor, record.decision(t, later), stored.decision(t, later))
		}
	}
}

func TestCronStarLedDayFieldSurvivesStorage(t *testing.T) {
	starLed := cronReference(t, "2026-09-01T00:00:00Z", "0 9 1-31 * */7", "UTC")
	restricted := cronRecord{parsedCron(t, "0 9 1-31 * 0", "UTC"), starLed.scheduledAt}
	eq(t, "expression", starLed.rule.Expression(), "0 9 1-31 * */7")
	eq(t, "star-led", starLed.decision(t, "2026-09-07T00:00:00Z").NextScheduledAt, "2026-09-13T09:00:00.000Z")
	eq(t, "restricted", restricted.decision(t, "2026-09-07T00:00:00Z").NextScheduledAt, "2026-09-07T09:00:00.000Z")
}

func TestCronRejections(t *testing.T) {
	for _, c := range [][3]string{
		{"six fields", "0 0 * * * *", `exactly five`},
		{"four fields", "0 0 * *", `exactly five`},
		{"a macro", "@daily", `exactly five`},
		{"last day", "0 0 L * *", `day-of-month`},
		{"nearest weekday", "0 0 15W * *", `day-of-month`},
		{"nth weekday", "0 0 * * 1#2", `day-of-week`},
		{"a month name", "0 0 * JAN *", `month`},
		{"a weekday name", "0 0 * * MON", `day-of-week`},
		{"minute above range", "60 0 * * *", `minute field value 60 is outside 0-59`},
		{"hour above range", "0 24 * * *", `hour field value 24 is outside 0-23`},
		{"day-of-month below range", "0 0 0 * *", `day-of-month field value 0 is outside 1-31`},
		{"day-of-month above range", "0 0 32 * *", `day-of-month field value 32 is outside 1-31`},
		{"month below range", "0 0 * 0 *", `month field value 0 is outside 1-12`},
		{"month above range", "0 0 * 13 *", `month field value 13 is outside 1-12`},
		{"weekday above range", "0 0 * * 8", `day-of-week field value 8 is outside 0-7`},
		{"inverted day-of-month range", "0 0 20-10 * *", `day-of-month field range 20-10 is inverted`},
		{"inverted month range", "0 0 * 12-1 *", `month field range 12-1 is inverted`},
		{"zero step", "*/0 * * * *", `minute field step must be a positive integer`},
		{"zero range step", "0-10/0 * * * *", `minute field step must be a positive integer`},
		{"empty first element", "0,,1 * * * *", `minute field must not contain an empty list element`},
		{"trailing comma", "0 0 * * 1,", `day-of-week field must not contain an empty list element`},
		{"a bare step", "5/2 * * * *", `minute field element "5/2"`},
		{"a bare star suffix", "*5 * * * *", `minute field element "\*5"`},
		{"a negative value", "-5 * * * *", `minute field element "-5"`},
		{"leading whitespace", " 0 0 * * *", `non-empty trimmed string`},
		{"trailing whitespace", "0 0 * * * ", `non-empty trimmed string`},
		{"empty text", "", `non-empty trimmed string`},
		{"blank text", " ", `non-empty trimmed string`},
	} {
		result := ParseCron(c[1], "UTC")
		if result.Kind != KindRejected || result.Reason != RecurrenceSyntax || !regexp.MustCompile(c[2]).MatchString(result.Detail) {
			t.Fatalf("%s: %+v", c[0], result)
		}
	}
}

func TestCronStrictlyFutureTarget(t *testing.T) {
	for _, c := range [][2]string{
		{"2026-09-16T09:29:59.999Z", "2026-09-16T09:30:00.000Z"},
		{"2026-09-16T09:30:00.000Z", "2026-09-17T09:30:00.000Z"},
		{"2026-09-16T09:30:00.001Z", "2026-09-17T09:30:00.000Z"},
	} {
		eq(t, c[0], cronReference(t, c[0], "30 9 * * *", "UTC").scheduledAt, c[1])
	}
	for _, c := range [][3]string{
		{"2026-04-01T00:00:00Z", "0 0 31 * *", "2026-05-31T00:00:00.000Z"},
		{"2026-01-01T00:00:00Z", "0 0 29 2 *", "2028-02-29T00:00:00.000Z"},
		{"2026-09-16T00:00:00Z", "0 0 1 * *", "2026-10-01T00:00:00.000Z"},
		{"2026-09-16T00:00:00Z", "0 0 * 1 *", "2027-01-01T00:00:00.000Z"},
	} {
		eq(t, c[1], cronReference(t, c[0], c[1], "UTC").scheduledAt, c[2])
	}
}

func TestCronDSTGapAndOverlap(t *testing.T) {
	record := cronReference(t, "2026-03-01T00:00:00Z", "30 2 * 3 0", "America/New_York")
	eq(t, "scheduled", record.scheduledAt, "2026-03-01T07:30:00.000Z")
	eq(t, "gap", record.decision(t, "2026-03-08T12:00:00Z"),
		RecurrenceOccurrence{"2026-03-01T07:30:00.000Z", "2026-03-15T06:30:00.000Z"})
	eq(t, "after gap", cronReference(t, "2026-03-02T00:00:00Z", "30 2 * 3 0", "America/New_York").scheduledAt,
		"2026-03-15T06:30:00.000Z")
	eq(t, "next week", record.decision(t, "2026-03-15T06:30:00Z"),
		RecurrenceOccurrence{"2026-03-15T06:30:00.000Z", "2026-03-22T06:30:00.000Z"})

	overlap := cronReference(t, "2026-10-25T00:00:00Z", "30 1 * 11 0", "America/New_York")
	eq(t, "overlap", overlap.scheduledAt, "2026-11-01T05:30:00.000Z")
	for _, now := range []string{"2026-11-01T05:30:00Z", "2026-11-01T06:00:00Z", "2026-11-01T06:30:00Z"} {
		eq(t, now, overlap.decision(t, now), RecurrenceOccurrence{"2026-11-01T05:30:00.000Z", "2026-11-08T06:30:00.000Z"})
	}
}

func TestCronDayFieldSelection(t *testing.T) {
	for _, c := range [][4]string{
		{"friday the 13th matches an earlier Friday", "2026-09-01T00:00:00Z", "0 0 13 * 5", "2026-09-04T00:00:00.000Z"},
		{"friday the 13th matches the 13th alone", "2026-09-12T00:00:00Z", "0 0 13 * 5", "2026-09-13T00:00:00.000Z"},
		{"a restricted day-of-month constrains alone", "2026-09-01T00:00:00Z", "0 0 13 * *", "2026-09-13T00:00:00.000Z"},
		{"a restricted day-of-week constrains alone", "2026-09-01T00:00:00Z", "0 0 * * 5", "2026-09-04T00:00:00.000Z"},
		{"two stars match every date", "2026-09-01T00:00:00Z", "0 0 * * *", "2026-09-02T00:00:00.000Z"},
		{"an explicit full day-of-month stays restricted", "2026-09-01T00:00:00Z", "0 0 1-31 * 5", "2026-09-02T00:00:00.000Z"},
		{"an explicit full day-of-week stays restricted", "2026-09-01T00:00:00Z", "0 0 13 * 0-7", "2026-09-02T00:00:00.000Z"},
		{"a stepped day-of-month star accepts an odd matching Monday", "2026-09-01T00:00:00Z", "0 9 */2 * 1", "2026-09-07T09:00:00.000Z"},
		{"a stepped day-of-month star rejects an even matching Monday", "2026-09-13T00:00:00Z", "0 9 */2 * 1", "2026-09-21T09:00:00.000Z"},
		{"a stepped day-of-week star still requires its own match", "2026-09-02T00:00:00Z", "0 9 1-31 * */2", "2026-09-03T09:00:00.000Z"},
		{"two stepped stars require both fields", "2026-09-02T00:00:00Z", "0 9 */2 * */2", "2026-09-03T09:00:00.000Z"},
		{"a stepped day-of-month star with a bare day-of-week star", "2026-09-02T00:00:00Z", "0 9 */2 * *", "2026-09-03T09:00:00.000Z"},
		{"a bare day-of-month star with a stepped day-of-week star", "2026-09-02T00:00:00Z", "0 9 * * */2", "2026-09-03T09:00:00.000Z"},
		{"a bare day-of-month star keeps only the weekday restriction", "2026-09-13T00:00:00Z", "0 9 * * 1", "2026-09-14T09:00:00.000Z"},
	} {
		eq(t, c[0], cronReference(t, c[1], c[2], "UTC").scheduledAt, c[3])
	}
}

func TestCronLatestDueOccurrence(t *testing.T) {
	record := cronReference(t, "2026-09-15T00:00:00Z", "0 9,17 * * *", "UTC")
	eq(t, "scheduled", record.scheduledAt, "2026-09-15T09:00:00.000Z")
	eq(t, "same date", record.decision(t, "2026-09-15T10:00:00Z"),
		RecurrenceOccurrence{"2026-09-15T09:00:00.000Z", "2026-09-15T17:00:00.000Z"})
	eq(t, "later time", record.decision(t, "2026-09-15T20:00:00Z"),
		RecurrenceOccurrence{"2026-09-15T17:00:00.000Z", "2026-09-16T09:00:00.000Z"})

	pinned := cronRecord{record.rule, "2026-09-15T12:00:00.000Z"}
	eq(t, "pinned", pinned.decision(t, "2026-09-15T12:30:00Z"),
		RecurrenceOccurrence{pinned.scheduledAt, "2026-09-15T17:00:00.000Z"})
	eq(t, "pinned later", pinned.decision(t, "2026-09-15T17:30:00Z"),
		RecurrenceOccurrence{"2026-09-15T17:00:00.000Z", "2026-09-16T09:00:00.000Z"})

	weekdays := cronReference(t, "2026-06-01T00:00:00Z", "0 9 * * 1-5", "UTC")
	eq(t, "weekday", weekdays.scheduledAt, "2026-06-01T09:00:00.000Z")
	eq(t, "downtime", weekdays.decision(t, "2026-09-16T08:59:59Z"),
		RecurrenceOccurrence{"2026-09-15T09:00:00.000Z", "2026-09-16T09:00:00.000Z"})
	eq(t, "on time", weekdays.decision(t, "2026-09-16T09:00:00Z"),
		RecurrenceOccurrence{"2026-09-16T09:00:00.000Z", "2026-09-17T09:00:00.000Z"})
}

func TestCronUnsatisfiableRuleKeepsCommittedTarget(t *testing.T) {
	impossible := cronRecord{parsedCron(t, "0 0 30 2 *", "UTC"), "2026-09-15T00:00:00.000Z"}
	eq(t, "impossible", impossible.decision(t, "2026-09-16T00:00:00Z"), RecurrenceOccurrence{OccurrenceAt: impossible.scheduledAt})
}

func TestCronFloorAndCeiling(t *testing.T) {
	eq(t, "floor", cronReference(t, "0001-01-01T00:00:00Z", "30 0 * * *", "UTC").scheduledAt, "0001-01-01T00:30:00.000Z")
	eq(t, "east", cronReference(t, "0001-01-01T00:00:00Z", "0 0 * * *", "Etc/GMT-1").scheduledAt, "0001-01-01T23:00:00.000Z")
	eq(t, "early decision", cronReference(t, "0001-01-01T00:00:00Z", "0 0 * * *", "UTC").decision(t, "0001-01-02T00:00:00Z"),
		RecurrenceOccurrence{"0001-01-02T00:00:00.000Z", "0001-01-03T00:00:00.000Z"})
	west := cronReference(t, "0001-01-01T00:01:00Z", "* * * * *", "Etc/GMT+1")
	eq(t, "west", west.decision(t, "0001-01-01T00:30:00Z"),
		RecurrenceOccurrence{"0001-01-01T00:30:00.000Z", "0001-01-01T00:31:00.000Z"})
	last := cronReference(t, "9999-12-31T23:00:00Z", "* * * * *", "UTC")
	eq(t, "last", last.decision(t, "9999-12-31T23:59:59.999Z"), RecurrenceOccurrence{OccurrenceAt: "9999-12-31T23:59:00.000Z"})
	eq(t, "exhausted", next(t, parsedCron(t, "* * * * *", "UTC"), ms(t, "9999-12-31T23:59:00Z")), "")
}
