// Port of DSH packages/util/time/src/rrule.ts.
//
// Bounded RFC 5545 recurrence over UTC or explicit local wall time. The
// recurrence-library calls (`rrulestr(...).all/after`) go to the port in
// rrule_library.go.

package time

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	stdtime "time"
)

// validatedZone requires a canonical zone while retaining the parser's
// validation result.
func validatedZone(value string) string {
	result := CanonicalizeTimeZone(value)
	if result.Kind == KindRejected {
		panic(&recurrenceInputError{reason: RecurrenceTimeZone,
			message: "TZID must be UTC or a valid IANA Area/Location name.", cause: result})
	}
	return result.TimeZone
}

const (
	// maxRRuleCount is the largest accepted COUNT; a longer finite recurrence
	// uses UNTIL.
	maxRRuleCount = 1_000
	// maxPeriodCandidates is the largest number of occurrences that one FREQ
	// period may generate: every minute of one week.
	maxPeriodCandidates = 10_080
	// maxSetPositions is the largest number of BYSETPOS values.
	maxSetPositions = 31
	// minRRuleYear is the earliest DTSTART and UNTIL year; the recurrence
	// library reads years 0000 through 0099 as 1900 through 1999.
	minRRuleYear = 100
)

// lastRRuleWallMS is the latest wall time that the recurrence library can
// generate or read as a DTSTART (9999-12-31T23:59:59Z).
const lastRRuleWallMS int64 = 253402300799000

// cyclePeriods is the FREQ periods in one 400-year Gregorian cycle; after a
// cycle, weekdays and leap days repeat.
var cyclePeriods = map[string]int64{
	"MINUTELY": 210_379_680,
	"HOURLY":   3_506_328,
	"DAILY":    146_097,
	"WEEKLY":   20_871,
	"MONTHLY":  4_800,
	"YEARLY":   400,
}

// cycleMS is the length of one 400-year Gregorian cycle in milliseconds.
const cycleMS int64 = 146_097 * msPerDay

// rruleWeekdays is the RFC 5545 weekday codes; index 0 is Monday, as in the
// recurrence library.
var rruleWeekdays = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

var supportedParts = []string{
	"FREQ", "INTERVAL", "COUNT", "UNTIL", "WKST", "BYSECOND", "BYMINUTE", "BYHOUR", "BYDAY", "BYMONTHDAY",
	"BYYEARDAY", "BYWEEKNO", "BYMONTH", "BYSETPOS",
}

// listRange is the inclusive range of one numeric BY list; a range with a
// negative minimum excludes 0.
type listRange struct {
	key      string
	min, max int
}

var listRanges = []listRange{
	{"BYSECOND", 0, 59},
	{"BYMINUTE", 0, 59},
	{"BYHOUR", 0, 23},
	{"BYMONTHDAY", -31, 31},
	{"BYYEARDAY", -366, 366},
	{"BYWEEKNO", -53, 53},
	{"BYMONTH", 1, 12},
	{"BYSETPOS", -366, 366},
}

// timeParts is the BY lists whose values the recurrence library combines into
// the times of one day.
var timeParts = []string{"BYHOUR", "BYMINUTE", "BYSECOND"}

var (
	dtstartUTC      = regexp.MustCompile(`^DTSTART:\d{8}T\d{6}Z$`)
	dtstartZoned    = regexp.MustCompile(`^DTSTART;TZID=[^:;]+:\d{8}T\d{6}$`)
	basicUTC        = regexp.MustCompile(`^\d{8}T\d{6}Z$`)
	unsignedInteger = regexp.MustCompile(`^\d+$`)
	signedInteger   = regexp.MustCompile(`^[+-]?\d+$`)
	weekdaySelector = regexp.MustCompile(`^(?:[+-]?(?:[1-9]|[1-4]\d|5[0-3]))?(?:MO|TU|WE|TH|FR|SA|SU)$`)
)

// byDayCounts is the BYDAY entry counts; an ordinal entry such as `2TU`
// selects at most one day of its month or year.
type byDayCounts struct {
	entries  int
	ordinals int
}

// ruleValues is the decoded RRULE values used by the combination and cost
// checks.
type ruleValues struct {
	frequency string
	interval  float64
	count     int // 0 when absent
	until     int64
	hasUntil  bool
	weekStart int
	lists     map[string][]int
	byDay     *byDayCounts
}

// rulePart is one RRULE `KEY=value` part, kept in input order.
type rulePart struct {
	key, text string
}

type ruleParts []rulePart

func (p ruleParts) get(key string) (string, bool) {
	for _, part := range p {
		if part.key == key {
			return part.text, true
		}
	}
	return "", false
}

func (p ruleParts) set(key, text string) ruleParts {
	for index := range p {
		if p[index].key == key {
			p[index].text = text
			return p
		}
	}
	return append(p, rulePart{key, text})
}

func (p ruleParts) without(key string) ruleParts {
	return slices.DeleteFunc(p, func(part rulePart) bool { return part.key == key })
}

// preparedRRule is one validated rule and the recurrence-library input for its
// UTC-shaped local wall time.
type preparedRRule struct {
	// normalized is the trimmed two-line input; stored records keep this text.
	normalized string
	// timeZone is the canonical zone; `UTC` when DTSTART ends in Z.
	timeZone string
	loc      *stdtime.Location
	// start is the DTSTART wall time as UTC-shaped epoch milliseconds.
	start     int64
	frequency string
	interval  int64
	weekStart int
	count     int // 0 when absent
	// limit is the UNTIL instant, or the latest four-digit-year instant.
	limit int64
	// recurrence is the RRULE parts with explicit DTSTART-derived defaults,
	// ascending time lists, and without COUNT and UNTIL.
	recurrence ruleParts
	// invalidRunLimit is the wall-time length of one complete calendar and
	// INTERVAL cycle; a longer run of gap wall times never ends.
	invalidRunLimit float64
}

// occurrenceWindow is the latest occurrence at or before a decision time and
// the first occurrence after it.
type occurrenceWindow struct {
	latest, next       int64
	hasLatest, hasNext bool
}

// basicTime reads a matched basic date-time `YYYYMMDDTHHMMSS` as UTC-shaped
// epoch milliseconds, rejecting normalization.
func basicTime(field, text string) int64 {
	num := func(from, to int) int64 {
		v, _ := strconv.ParseInt(text[from:to], 10, 64)
		return v
	}
	year, month, day := num(0, 4), num(4, 6), num(6, 8)
	hour, minute, second := num(9, 11), num(11, 13), num(13, 15)
	message := field + " must be a real calendar date and time in years 0100 through 9999."
	if year < minRRuleYear || !validDate(year, month, day) || hour > 23 || minute > 59 || second > 59 {
		panic(inputError(RecurrenceSyntax, message))
	}
	return utcEpoch(year, month, day, hour, minute, second, 0)
}

// recurrenceLines splits the input into its trimmed DTSTART and RRULE lines.
func recurrenceLines(value string) (string, string) {
	var lines []string
	for _, line := range strings.Split(jsTrim(strings.ReplaceAll(value, "\r\n", "\n")), "\n") {
		if line = jsTrim(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "DTSTART") || !strings.HasPrefix(lines[1], "RRULE:") {
		panic(inputError(RecurrenceSyntax, "rrule must contain one DTSTART line followed by one RRULE line."))
	}
	return lines[0], lines[1]
}

// parseStart reads DTSTART as its canonical zone and UTC-shaped wall time.
func parseStart(line string) (string, int64) {
	if dtstartUTC.MatchString(line) {
		return "UTC", basicTime("DTSTART", line[len(line)-16:len(line)-1])
	}
	if !dtstartZoned.MatchString(line) {
		panic(inputError(RecurrenceSyntax, "DTSTART must use UTC with Z or a local date-time with an explicit TZID."))
	}
	return validatedZone(line[len("DTSTART;TZID=") : len(line)-16]), basicTime("DTSTART", line[len(line)-15:])
}

// splitRuleParts splits the RRULE line into its parts in input order.
func splitRuleParts(line string) ruleParts {
	var parts ruleParts
	for _, component := range strings.Split(line[len("RRULE:"):], ";") {
		separator := strings.Index(component, "=")
		if separator <= 0 || separator+1 >= len(component) {
			panic(inputError(RecurrenceSyntax, "RRULE fields must be non-empty and unique."))
		}
		key, text := component[:separator], component[separator+1:]
		if _, seen := parts.get(key); seen {
			panic(inputError(RecurrenceSyntax, "RRULE fields must be non-empty and unique."))
		}
		if !slices.Contains(supportedParts, key) {
			panic(inputError(RecurrenceSyntax, "RRULE supports only "+strings.Join(supportedParts, ", ")+"."))
		}
		parts = append(parts, rulePart{key, text})
	}
	return parts
}

// frequencyOf reads FREQ; SECONDLY is valid RFC 5545 but violates the
// 60-second occurrence spacing.
func frequencyOf(text string, present bool) string {
	if !present {
		panic(inputError(RecurrenceSyntax, "RRULE must contain FREQ."))
	}
	if text == "SECONDLY" {
		panic(inputError(RecurrenceDensity, "FREQ=SECONDLY is not supported; occurrences must be at least 60 seconds apart."))
	}
	if _, ok := cyclePeriods[text]; !ok {
		panic(inputError(RecurrenceSyntax, "FREQ must be MINUTELY, HOURLY, DAILY, WEEKLY, MONTHLY, or YEARLY."))
	}
	return text
}

// positiveValue reads an optional unsigned part from 1 through max.
func positiveValue(text string, present bool, max float64, message string) (float64, bool) {
	if !present {
		return 0, false
	}
	value := jsNumberOf(text)
	if !unsignedInteger.MatchString(text) || value < 1 || value > max {
		panic(inputError(RecurrenceSyntax, message))
	}
	return value, true
}

// untilOf reads an optional UNTIL as an actual UTC instant.
func untilOf(text string, present bool) (int64, bool) {
	if !present {
		return 0, false
	}
	if !basicUTC.MatchString(text) {
		panic(inputError(RecurrenceSyntax, "UNTIL must be an absolute UTC date-time ending in Z."))
	}
	return basicTime("UNTIL", text[:len(text)-1]), true
}

// weekStartOf reads WKST as a weekday index; RFC 5545 defaults it to Monday.
func weekStartOf(text string, present bool) int {
	if !present {
		text = "MO"
	}
	index := slices.Index(rruleWeekdays, text)
	if index < 0 {
		panic(inputError(RecurrenceSyntax, "WKST must be MO, TU, WE, TH, FR, SA, or SU."))
	}
	return index
}

// listValues reads one numeric BY list whose values are unique and in range.
func listValues(r listRange, text string) []int {
	signed := r.min < 0
	pattern := unsignedInteger
	if signed {
		pattern = signedInteger
	}
	var values []int
	seen := map[int]bool{}
	for _, item := range strings.Split(text, ",") {
		value := jsNumberOf(item)
		if !pattern.MatchString(item) || value < float64(r.min) || value > float64(r.max) || (signed && value == 0) {
			suffix := ""
			if signed {
				suffix = ", excluding 0"
			}
			panic(inputError(RecurrenceSyntax, r.key+" values must be integers from "+strconv.Itoa(r.min)+" to "+
				strconv.Itoa(r.max)+suffix+"."))
		}
		values = append(values, int(value))
		seen[int(value)] = true
	}
	if len(seen) != len(values) {
		panic(inputError(RecurrenceSyntax, r.key+" values must be unique."))
	}
	return values
}

// byDayOf reads an optional BYDAY list; `+2TU` and `2TU` select the same day.
func byDayOf(text string, present bool) *byDayCounts {
	if !present {
		return nil
	}
	selectors := strings.Split(text, ",")
	seen := map[string]bool{}
	ordinals := 0
	for _, selector := range selectors {
		if !weekdaySelector.MatchString(selector) {
			panic(inputError(RecurrenceSyntax, "BYDAY contains an invalid weekday selector."))
		}
		ordinal := selector[:len(selector)-2]
		n, _ := strconv.Atoi(strings.TrimPrefix(ordinal, "+"))
		seen[strconv.Itoa(n)+selector[len(selector)-2:]] = true
		if ordinal != "" {
			ordinals++
		}
	}
	if len(seen) != len(selectors) {
		panic(inputError(RecurrenceSyntax, "BYDAY values must be unique."))
	}
	return &byDayCounts{entries: len(selectors), ordinals: ordinals}
}

// decodeRuleValues decodes every RRULE part value.
func decodeRuleValues(parts ruleParts) ruleValues {
	frequency := frequencyOf(parts.get("FREQ"))
	intervalText, hasInterval := parts.get("INTERVAL")
	interval, hasInterval := positiveValue(intervalText, hasInterval, maxSafeInteger, "INTERVAL must be a positive safe integer.")
	countText, hasCount := parts.get("COUNT")
	count, _ := positiveValue(countText, hasCount, maxRRuleCount,
		"COUNT must be an integer from 1 to "+strconv.Itoa(maxRRuleCount)+"; use UNTIL for a longer finite recurrence.")
	until, hasUntil := untilOf(parts.get("UNTIL"))
	weekStart := weekStartOf(parts.get("WKST"))
	lists := map[string][]int{}
	for _, r := range listRanges {
		if text, ok := parts.get(r.key); ok {
			lists[r.key] = listValues(r, text)
		}
	}
	if !hasInterval {
		interval = 1
	}
	return ruleValues{frequency: frequency, interval: interval, count: int(count), until: until, hasUntil: hasUntil,
		weekStart: weekStart, lists: lists, byDay: byDayOf(parts.get("BYDAY"))}
}

// checkCombination rejects a part combination that RFC 5545 forbids or that
// breaks the 60-second occurrence spacing.
func checkCombination(values ruleValues) {
	frequency, lists, byDay := values.frequency, values.lists, values.byDay
	ordinals := 0
	if byDay != nil {
		ordinals = byDay.ordinals
	}
	if values.count != 0 && values.hasUntil {
		panic(inputError(RecurrenceSyntax, "RRULE must not contain both COUNT and UNTIL."))
	}
	if second, ok := lists["BYSECOND"]; ok && len(second) > 1 {
		panic(inputError(RecurrenceDensity, "BYSECOND must contain one value; occurrences must be at least 60 seconds apart."))
	}
	if (frequency == "MINUTELY" || frequency == "HOURLY") && (len(lists) > 0 || byDay != nil) {
		panic(inputError(RecurrenceSyntax, "FREQ="+frequency+
			" does not support BY rule parts; use FREQ=DAILY or FREQ=WEEKLY with BYHOUR and BYMINUTE."))
	}
	for _, key := range []string{"BYWEEKNO", "BYYEARDAY"} {
		if _, ok := lists[key]; ok && frequency != "YEARLY" {
			panic(inputError(RecurrenceSyntax, key+" requires FREQ=YEARLY."))
		}
	}
	if _, ok := lists["BYMONTHDAY"]; ok && frequency != "MONTHLY" && frequency != "YEARLY" {
		panic(inputError(RecurrenceSyntax, "BYMONTHDAY requires FREQ=MONTHLY or FREQ=YEARLY."))
	}
	if ordinals > 0 && frequency != "MONTHLY" && frequency != "YEARLY" {
		panic(inputError(RecurrenceSyntax, "BYDAY ordinals require FREQ=MONTHLY or FREQ=YEARLY."))
	}
	if _, ok := lists["BYWEEKNO"]; ok && ordinals > 0 {
		panic(inputError(RecurrenceSyntax, "BYDAY ordinals cannot be combined with BYWEEKNO."))
	}
	if _, ok := lists["BYSETPOS"]; ok && len(lists) == 1 && byDay == nil {
		panic(inputError(RecurrenceSyntax, "BYSETPOS requires another BY rule part."))
	}
}

// byDayDays answers an upper bound on BYDAY days in one month or year, or
// Infinity without BYDAY.
func byDayDays(byDay *byDayCounts, perWeekday float64) float64 {
	if byDay == nil {
		return math.Inf(1)
	}
	return float64(byDay.ordinals) + perWeekday*float64(byDay.entries-byDay.ordinals)
}

// periodDays answers an upper bound on the days that one FREQ period selects;
// the rule carries its DTSTART defaults explicitly. One BYWEEKNO value selects
// at most 9 days of a year.
func periodDays(values ruleValues) float64 {
	lists, byDay := values.lists, values.byDay
	size := func(key string) float64 {
		if list, ok := lists[key]; ok {
			return float64(len(list))
		}
		return math.Inf(1)
	}
	switch values.frequency {
	case "WEEKLY":
		return math.Min(7, byDayDays(byDay, 1))
	case "MONTHLY":
		return min(31, size("BYMONTHDAY"), byDayDays(byDay, 5))
	case "YEARLY":
		months, hasMonths := lists["BYMONTH"]
		if !hasMonths {
			return min(366, size("BYYEARDAY"), 12*size("BYMONTHDAY"), 9*size("BYWEEKNO"), byDayDays(byDay, 53))
		}
		m := float64(len(months))
		return min(31*m, size("BYYEARDAY"), m*size("BYMONTHDAY"), 9*size("BYWEEKNO"), m*byDayDays(byDay, 5))
	}
	return 1
}

// checkCost rejects a rule whose FREQ period can generate more occurrences
// than one enumeration may visit.
func checkCost(values ruleValues, rejectIneffectiveSetPositions bool) {
	times := 1.0
	for _, key := range timeParts {
		if list, ok := values.lists[key]; ok {
			times *= float64(len(list))
		}
	}
	candidates := periodDays(values) * times
	if candidates > maxPeriodCandidates {
		panic(inputError(RecurrenceDensity, "One FREQ period of this RRULE can contain up to "+jsNumber(candidates)+
			" occurrences; the limit is "+strconv.Itoa(maxPeriodCandidates)+"."))
	}
	positions := values.lists["BYSETPOS"]
	if rejectIneffectiveSetPositions && candidates == 1 && len(positions) > 0 {
		panic(inputError(RecurrenceSyntax, "BYSETPOS has no effect because one FREQ="+values.frequency+
			" period of this RRULE contains at most 1 occurrence. "+
			"BYSETPOS selects among the occurrences of one period; for example, "+
			"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1 selects the last weekday of each month."))
	}
	if len(positions) > maxSetPositions {
		panic(inputError(RecurrenceSyntax, "BYSETPOS must contain at most "+strconv.Itoa(maxSetPositions)+" values."))
	}
	for _, position := range positions {
		if math.Abs(float64(position)) > candidates {
			c := jsNumber(candidates)
			panic(inputError(RecurrenceSyntax, "BYSETPOS values must be from 1 to "+c+" or from -"+c+" to -1; "+
				"one FREQ period of this RRULE contains at most "+c+" occurrences."))
		}
	}
}

// startDefaults answers the parts that the recurrence library derives from
// DTSTART when a DAILY or longer rule omits them.
func startDefaults(values ruleValues, start int64) ruleParts {
	var defaults ruleParts
	frequency, lists, byDay := values.frequency, values.lists, values.byDay
	if frequency == "MINUTELY" || frequency == "HOURLY" {
		return defaults
	}
	day := floorDiv(start, msPerDay)
	tod := start - day*msPerDay
	_, month, date := civilFromDays(day)
	has := func(key string) bool { _, ok := lists[key]; return ok }
	if !has("BYHOUR") {
		defaults = append(defaults, rulePart{"BYHOUR", strconv.FormatInt(tod/msPerHour, 10)})
	}
	if !has("BYMINUTE") {
		defaults = append(defaults, rulePart{"BYMINUTE", strconv.FormatInt(tod%msPerHour/msPerMinute, 10)})
	}
	if !has("BYSECOND") {
		defaults = append(defaults, rulePart{"BYSECOND", strconv.FormatInt(tod%msPerMinute/msPerSecond, 10)})
	}
	if byDay != nil || has("BYMONTHDAY") || has("BYYEARDAY") || has("BYWEEKNO") {
		return defaults
	}
	if frequency == "WEEKLY" {
		defaults = append(defaults, rulePart{"BYDAY", rruleWeekdays[mondayWeekday(day)]})
	}
	if frequency == "MONTHLY" || frequency == "YEARLY" {
		defaults = append(defaults, rulePart{"BYMONTHDAY", strconv.FormatInt(date, 10)})
	}
	if frequency == "YEARLY" && !has("BYMONTH") {
		defaults = append(defaults, rulePart{"BYMONTH", strconv.FormatInt(month, 10)})
	}
	return defaults
}

// gcd answers the greatest common divisor of two positive integers.
func gcd(left, right int64) int64 {
	for right != 0 {
		left, right = right, left%right
	}
	return left
}

// prepareRRule validates a rule completely, then derives its enumeration
// inputs.
func prepareRRule(value string, rejectIneffectiveSetPositions bool) *preparedRRule {
	startLine, ruleLine := recurrenceLines(value)
	timeZone, start := parseStart(startLine)
	loc, err := loadLocation(timeZone)
	if err != nil {
		panic(err)
	}
	if _, ok := resolveWall(loc, start); !ok {
		panic(inputError(RecurrenceSyntax, "DTSTART must be a real local date and time in its time zone."))
	}
	parts := splitRuleParts(ruleLine)
	values := decodeRuleValues(parts)
	checkCombination(values)
	recurrence := slices.Clone(parts)
	recurrence = append(recurrence, startDefaults(values, start)...)
	recurrenceValues := decodeRuleValues(recurrence)
	checkCost(recurrenceValues, rejectIneffectiveSetPositions)
	recurrence = recurrence.without("COUNT").without("UNTIL")
	// The recurrence library combines the time lists in their given order, so
	// ascending lists enumerate each day in time order.
	for _, key := range timeParts {
		if list, ok := recurrenceValues.lists[key]; ok {
			sorted := slices.Sorted(slices.Values(list))
			texts := make([]string, len(sorted))
			for index, v := range sorted {
				texts[index] = strconv.Itoa(v)
			}
			recurrence = recurrence.set(key, strings.Join(texts, ","))
		}
	}
	limit := MaxFourDigitYearMS
	if values.hasUntil {
		limit = values.until
	}
	interval := int64(values.interval)
	return &preparedRRule{
		normalized:      startLine + "\n" + ruleLine,
		timeZone:        timeZone,
		loc:             loc,
		start:           start,
		frequency:       values.frequency,
		interval:        interval,
		weekStart:       values.weekStart,
		count:           values.count,
		limit:           limit,
		recurrence:      recurrence,
		invalidRunLimit: float64(cycleMS) * float64(interval) / float64(gcd(interval, cyclePeriods[values.frequency])),
	}
}

// wallOf expresses an actual instant as UTC-shaped wall time in a zone.
func (p *preparedRRule) wallOf(epoch int64) int64 {
	return epoch + offsetMillis(p.loc, epoch)
}

// instantOf resolves a UTC-shaped wall time to its earlier actual instant; the
// boolean is false inside a forward transition.
func (p *preparedRRule) instantOf(wall int64) (int64, bool) {
	return resolveWall(p.loc, wall)
}

// weekStartDay answers the epoch day of the week start at or before an epoch
// day; epoch day 0 is a Thursday.
func weekStartDay(day int64, weekStart int) int64 {
	return day - floorMod(day+3-int64(weekStart), 7)
}

// monthIndexOf answers the absolute month number of UTC-shaped epoch
// milliseconds.
func monthIndexOf(epoch int64) int64 {
	y, m, _ := civilFromDays(floorDiv(epoch, msPerDay))
	return y*12 + m - 1
}

// yearOf answers the year of UTC-shaped epoch milliseconds.
func yearOf(epoch int64) int64 {
	y, _, _ := civilFromDays(floorDiv(epoch, msPerDay))
	return y
}

// floorStep answers the latest point `origin + k * interval * unit` at or
// before value. A step wider than any representable span (JS computes it in
// floating point) leaves origin for every value at or after it.
func floorStep(origin, value, interval, unit int64) int64 {
	if interval > math.MaxInt64/4/unit {
		if value >= origin {
			return origin
		}
		return math.MinInt64 / 2
	}
	step := interval * unit
	return origin + floorDiv(value-origin, step)*step
}

// periodStart answers the start of the INTERVAL-aligned FREQ period that
// contains a wall time at or after DTSTART.
func (p *preparedRRule) periodStart(wall int64) int64 {
	start, interval := p.start, p.interval
	switch p.frequency {
	case "MINUTELY":
		return floorStep(start, wall, interval, msPerMinute)
	case "HOURLY":
		return floorStep(start, wall, interval, msPerHour)
	case "DAILY":
		return floorStep(floorDiv(start, msPerDay), floorDiv(wall, msPerDay), interval, 1) * msPerDay
	case "WEEKLY":
		return floorStep(weekStartDay(floorDiv(start, msPerDay), p.weekStart),
			weekStartDay(floorDiv(wall, msPerDay), p.weekStart), interval, 7) * msPerDay
	case "MONTHLY":
		month := floorStep(monthIndexOf(start), monthIndexOf(wall), interval, 1)
		return daysFromCivil(floorDiv(month, 12), floorMod(month, 12)+1, 1) * msPerDay
	default: // YEARLY
		return daysFromCivil(floorStep(yearOf(start), yearOf(wall), interval, 1), 1, 1) * msPerDay
	}
}

// periodAnchor answers the enumeration start for the period that contains a
// wall time. The first period keeps the original DTSTART, because the library
// truncates a first WEEKLY period at DTSTART.
func (p *preparedRRule) periodAnchor(wall int64) int64 {
	if wall > p.start {
		return max(p.periodStart(wall), p.start)
	}
	return p.start
}

// libraryRule builds the library rule that enumerates UTC-shaped wall times
// from a period start (DSH `rrulestr('DTSTART:<anchor>Z\n' + recurrence)`).
func (p *preparedRRule) libraryRule(anchor int64) (*libRule, int64) {
	// basic() truncates the anchor to whole seconds.
	anchor = floorDiv(anchor, msPerSecond) * msPerSecond
	return newLibRule(p.recurrence, anchor), anchor
}

// hasCandidate reports whether the rule can generate a wall time. Whole
// 400-year cycles preserve the Gregorian calendar, so the scan starts at the
// latest equivalent period that leaves one complete calendar and INTERVAL
// cycle before year 9999.
func (p *preparedRRule) hasCandidate() bool {
	if p.frequency == "MINUTELY" || p.frequency == "HOURLY" {
		return true
	}
	first := p.periodStart(p.start)
	firstYear := float64(yearOf(first))
	years := float64(cyclePeriods["YEARLY"])
	cycleYears := years * float64(p.interval) / float64(gcd(p.interval, cyclePeriods[p.frequency]))
	floorCycles := math.Floor((9999 - firstYear - cycleYears - 1) / years)
	lower := 0.0
	if firstYear < minRRuleYear {
		lower = 1
	}
	cycles := int64(math.Max(lower, floorCycles))
	rule, anchor := p.libraryRule(first + cycles*cycleMS)
	_, ok := rule.after(anchor, anchor)
	return ok
}

// scanWindow finds the latest occurrence at or before a decision among wall
// times from one start, and the first later occurrence. Wall times at or
// before the decision wall time convert to instants only from the latest one
// backwards.
func (p *preparedRRule) scanWindow(fromWall, decision int64) occurrenceWindow {
	var window occurrenceWindow
	if fromWall > lastRRuleWallMS {
		return window
	}
	bound := min(decision, p.limit)
	boundWall := p.wallOf(bound)
	var below []int64
	lastValidWall := boundWall
	rule, anchor := p.libraryRule(p.periodAnchor(fromWall))
	rule.iterate(anchor, func(wall int64) bool {
		if wall < fromWall {
			return true
		}
		if wall <= boundWall {
			below = append(below, wall)
			return true
		}
		// UTC offsets are shorter than one day.
		if wall >= p.limit+msPerDay {
			return false
		}
		instant, ok := p.instantOf(wall)
		if !ok {
			return float64(wall-lastValidWall) <= p.invalidRunLimit
		}
		lastValidWall = wall
		if instant <= bound {
			window.latest, window.hasLatest = instant, true
			return true
		}
		if instant <= p.limit {
			window.next, window.hasNext = instant, true
		}
		return false
	})
	for !window.hasLatest && len(below) > 0 {
		wall := below[len(below)-1]
		below = below[:len(below)-1]
		if instant, ok := p.instantOf(wall); ok && instant <= bound {
			window.latest, window.hasLatest = instant, true
		}
	}
	return window
}

// dispatchWindow finds the latest due occurrence; the window starts two days
// before the decision and doubles while it has none.
func (p *preparedRRule) dispatchWindow(saved, decision int64) occurrenceWindow {
	savedWall := p.wallOf(saved)
	boundWall := p.wallOf(min(decision, p.limit))
	for span := int64(2 * msPerDay); ; span *= 2 {
		fromWall := max(boundWall-span, savedWall)
		window := p.scanWindow(fromWall, decision)
		if window.hasLatest || fromWall == savedWall {
			return window
		}
	}
}

// countWindow enumerates distinct COUNT instances from DTSTART through the
// first occurrence after a decision.
func (p *preparedRRule) countWindow(decision int64, count int) occurrenceWindow {
	var window occurrenceWindow
	remaining := count
	lastValidWall := p.start
	rule, anchor := p.libraryRule(p.start)
	rule.iterate(anchor, func(wall int64) bool {
		instant, ok := p.instantOf(wall)
		if !ok {
			return float64(wall-lastValidWall) <= p.invalidRunLimit
		}
		if window.hasLatest && instant == window.latest {
			return true
		}
		lastValidWall = wall
		if instant > decision {
			if instant <= MaxFourDigitYearMS {
				window.next, window.hasNext = instant, true
			}
			return false
		}
		window.latest, window.hasLatest = instant, true
		remaining--
		return remaining > 0
	})
	return window
}

// nextOccurrence formats the first occurrence strictly after a representable
// reference time.
func (p *preparedRRule) nextOccurrence(after int64) (string, bool) {
	if !p.hasCandidate() {
		return "", false
	}
	var window occurrenceWindow
	if p.count == 0 {
		window = p.scanWindow(p.wallOf(after), after)
	} else {
		window = p.countWindow(after, p.count)
	}
	if !window.hasNext {
		return "", false
	}
	return isoString(window.next), true
}

// RRule is a parsed two-line DTSTART/RRULE value with bounded occurrence
// arithmetic. Values are immutable.
type RRule struct {
	prepared *preparedRRule
}

// RRuleParseOptions is the optional stricter authoring profile of ParseRRule.
type RRuleParseOptions struct {
	// RejectIneffectiveSetPositions refuses BYSETPOS on a rule whose FREQ
	// period holds at most one occurrence.
	RejectIneffectiveSetPositions bool
}

// ParseRRule validates syntax and enumeration cost before any occurrence
// search (DSH RRule.parse). expression is exactly one DTSTART line followed by
// one RRULE line. It answers a bounded parsed value, or a syntax, zone, or
// density refusal.
func ParseRRule(expression string, options RRuleParseOptions) RecurrenceResult[*RRule] {
	return parseRecurrence(func() *RRule {
		return &RRule{prepared: prepareRRule(expression, options.RejectIneffectiveSetPositions)}
	})
}

// Expression is the trimmed two-line expression; DTSTART owns the zone and
// recurrence anchor.
func (r *RRule) Expression() string { return r.prepared.normalized }

// TimeZone is the canonical zone from DTSTART, or UTC for a Z start.
func (r *RRule) TimeZone() string { return r.prepared.timeZone }

// Next answers the first occurrence strictly after the explicit lower bound.
// The boolean is false at exhaustion of the accepted rule; the error is a
// *RangeError when after is not a four-digit-year instant.
func (r *RRule) Next(after int64) (string, bool, error) {
	if !IsFourDigitYearInstant(after) {
		return "", false, &RangeError{Message: "RRULE lower bound must be a four-digit-year instant"}
	}
	next, ok := r.prepared.nextOccurrence(after)
	return next, ok, nil
}

// Resolve answers the latest due occurrence and first future occurrence,
// retaining the committed floor. scheduledAt is the canonical four-digit-year
// UTC occurrence with milliseconds; acceptedAt is the representable decision
// time at or after it. The error is a *RangeError when either instant is
// invalid or the decision precedes the committed occurrence.
func (r *RRule) Resolve(scheduledAt string, acceptedAt int64) (RecurrenceOccurrence, error) {
	savedTarget, err := recurrenceDecision(scheduledAt, acceptedAt)
	if err != nil {
		return RecurrenceOccurrence{}, err
	}
	p := r.prepared
	var window occurrenceWindow
	if p.count == 0 {
		window = p.dispatchWindow(savedTarget, acceptedAt)
	} else {
		window = p.countWindow(acceptedAt, p.count)
	}
	occurrenceAt := savedTarget
	if window.hasLatest {
		occurrenceAt = max(window.latest, savedTarget)
	}
	occurrence := RecurrenceOccurrence{OccurrenceAt: isoString(occurrenceAt)}
	if window.hasNext {
		occurrence.NextScheduledAt = isoString(window.next)
	}
	return occurrence, nil
}
