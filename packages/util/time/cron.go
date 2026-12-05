// Port of DSH packages/util/time/src/cron.ts.
//
// Strict five-field Cron parsing and bounded, zone-aware occurrence
// arithmetic. Local dates are epoch days (DSH: Temporal.PlainDate).

package time

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	stdtime "time"
)

// CronSearchHorizonYears is the Gregorian calendar repetition that bounds both
// forward and backward searches.
const CronSearchHorizonYears = 400

// cronFieldSpec is the bounds of one field of the supported five-field cron
// dialect.
type cronFieldSpec struct {
	// name is used in diagnostics.
	name string
	// min is the lowest value accepted in the input dialect.
	min int
	// max is the highest value accepted in the input dialect; Sunday accepts
	// both 0 and 7.
	max int
	// canonicalMax is the highest value retained after folding Sunday 7 onto 0.
	canonicalMax int
}

var cronFields = [5]cronFieldSpec{
	{name: "minute", min: 0, max: 59, canonicalMax: 59},
	{name: "hour", min: 0, max: 23, canonicalMax: 23},
	{name: "day-of-month", min: 1, max: 31, canonicalMax: 31},
	{name: "month", min: 1, max: 12, canonicalMax: 12},
	{name: "day-of-week", min: 0, max: 7, canonicalMax: 6},
}

// parsedCronField is one parsed cron field: its matched values, canonical
// spelling, and Vixie star flag.
type parsedCronField struct {
	values    []int
	canonical string
	star      bool
}

var (
	cronStarStep = regexp.MustCompile(`^\*/(\d+)$`)
	cronElement  = regexp.MustCompile(`^(\d+)(?:-(\d+))?(?:/(\d+))?$`)
)

func invalidCronField(spec cronFieldSpec, element string) *recurrenceInputError {
	return inputError(RecurrenceSyntax, "cron.expression "+spec.name+" field element "+jsonString(element)+
		" must be *, a value, a-b, */n, a-b/n, or a comma-separated list of those.")
}

func cronFieldValue(text string, spec cronFieldSpec) int {
	value := jsNumberOf(text)
	if !isSafeInteger(value) || value < float64(spec.min) || value > float64(spec.max) {
		panic(inputError(RecurrenceSyntax, "cron.expression "+spec.name+" field value "+text+" is outside "+
			strconv.Itoa(spec.min)+"-"+strconv.Itoa(spec.max)+"."))
	}
	return int(value)
}

func cronFieldStep(text string, spec cronFieldSpec) int {
	step := jsNumberOf(text)
	if !isSafeInteger(step) || step < 1 {
		panic(inputError(RecurrenceSyntax, "cron.expression "+spec.name+" field step must be a positive integer."))
	}
	if step > float64(spec.max-spec.min+1) {
		// Any larger step walks to the same single minimum.
		return spec.max - spec.min + 1
	}
	return int(step)
}

func foldCron(spec cronFieldSpec, value int) int {
	if spec.canonicalMax != spec.max && value == spec.max {
		return spec.min
	}
	return value
}

func sortedSet(set map[int]bool) []int {
	values := make([]int, 0, len(set))
	for value := range set {
		values = append(values, value)
	}
	slices.Sort(values)
	return values
}

// cronFieldValues expands one comma-separated cron field into its matched
// value set.
func cronFieldValues(raw string, spec cronFieldSpec) []int {
	matched := map[int]bool{}
	for _, element := range strings.Split(raw, ",") {
		if element == "" {
			panic(inputError(RecurrenceSyntax, "cron.expression "+spec.name+" field must not contain an empty list element."))
		}
		if element == "*" {
			for value := spec.min; value <= spec.max; value++ {
				matched[value] = true
			}
			continue
		}
		if strings.HasPrefix(element, "*") {
			stepped := cronStarStep.FindStringSubmatch(element)
			if stepped == nil {
				panic(invalidCronField(spec, element))
			}
			step := cronFieldStep(stepped[1], spec)
			for value := spec.min; value <= spec.max; value += step {
				matched[value] = true
			}
			continue
		}
		parsed := cronElement.FindStringSubmatch(element)
		if parsed == nil {
			panic(invalidCronField(spec, element))
		}
		start := cronFieldValue(parsed[1], spec)
		end, stepText := parsed[2], parsed[3]
		if end == "" {
			if stepText != "" {
				panic(invalidCronField(spec, element))
			}
			matched[start] = true
			continue
		}
		last := cronFieldValue(end, spec)
		if start > last {
			panic(inputError(RecurrenceSyntax, "cron.expression "+spec.name+" field range "+strconv.Itoa(start)+"-"+
				strconv.Itoa(last)+" is inverted."))
		}
		step := 1
		if stepText != "" {
			step = cronFieldStep(stepText, spec)
		}
		for value := start; value <= last; value += step {
			matched[value] = true
		}
	}
	folded := map[int]bool{}
	for value := range matched {
		folded[foldCron(spec, value)] = true
	}
	return sortedSet(folded)
}

// encodeCronField encodes one matched value set as the shortest equivalent
// comma-separated cron field, never spelled with a leading `*`.
func encodeCronField(values []int) string {
	first := values[0]
	if len(values) == 1 {
		return strconv.Itoa(first)
	}
	last := values[len(values)-1]
	step := values[1] - first
	uniform := true
	for index := 2; index < len(values); index++ {
		if values[index]-values[index-1] != step {
			uniform = false
			break
		}
	}
	if uniform {
		if step == 1 {
			return strconv.Itoa(first) + "-" + strconv.Itoa(last)
		}
		return strconv.Itoa(first) + "-" + strconv.Itoa(last) + "/" + strconv.Itoa(step)
	}
	run := func(from, to int) string {
		if from == to {
			return strconv.Itoa(from)
		}
		return strconv.Itoa(from) + "-" + strconv.Itoa(to)
	}
	parts := []string{}
	runStart := first
	for index := 1; index < len(values); index++ {
		current, previous := values[index], values[index-1]
		if current == previous+1 {
			continue
		}
		parts = append(parts, run(runStart, previous))
		runStart = current
	}
	parts = append(parts, run(runStart, values[len(values)-1]))
	return strings.Join(parts, ",")
}

// starWalk is one uniform walk from a field's minimum, folded exactly as a
// parsed field folds.
func starWalk(spec cronFieldSpec, step int) []int {
	walked := map[int]bool{}
	for value := spec.min; value <= spec.max; value += step {
		walked[foldCron(spec, value)] = true
	}
	return sortedSet(walked)
}

// encodeStarCronField is the canonical spelling of a field whose text started
// with `*`: the bare star for every value, otherwise the widest star-step walk
// plus any remaining values as a list.
func encodeStarCronField(values []int, spec cronFieldSpec) string {
	if len(values) == spec.canonicalMax-spec.min+1 {
		return "*"
	}
	present := map[int]bool{}
	for _, value := range values {
		present[value] = true
	}
	bestStep := 0
	var bestWalk []int
	for step := 1; step <= spec.max-spec.min+1; step++ {
		walk := starWalk(spec, step)
		if len(walk) <= len(bestWalk) {
			continue
		}
		all := true
		for _, value := range walk {
			if !present[value] {
				all = false
				break
			}
		}
		if all {
			bestStep, bestWalk = step, walk
		}
	}
	if bestStep == 0 {
		panic(inputError(RecurrenceSyntax, spec.name+" cannot keep a leading `*`."))
	}
	walked := map[int]bool{}
	for _, value := range bestWalk {
		walked[value] = true
	}
	var remaining []int
	for _, value := range values {
		if !walked[value] {
			remaining = append(remaining, value)
		}
	}
	walkText := "*/" + strconv.Itoa(bestStep)
	if len(remaining) == 0 {
		return walkText
	}
	return walkText + "," + encodeCronField(remaining)
}

// parseCronField parses one cron field into its matched values, canonical
// spelling, and star flag. The star flag tests the field text's first
// character, which is how Vixie sets DOM_STAR/DOW_STAR.
func parseCronField(raw string, spec cronFieldSpec) parsedCronField {
	values := cronFieldValues(raw, spec)
	star := strings.HasPrefix(raw, "*")
	canonical := encodeCronField(values)
	if star {
		canonical = encodeStarCronField(values, spec)
	}
	return parsedCronField{values: values, canonical: canonical, star: star}
}

// CronFields is a parsed five-field cron rule: canonical text plus every
// field's matched values. Treat the slices as read-only.
type CronFields struct {
	// Expression is the canonical expression stored in the durable record.
	Expression string `json:"expression"`
	// Minutes is the unique ascending matched minutes.
	Minutes []int `json:"minutes"`
	// Hours is the unique ascending matched hours.
	Hours []int `json:"hours"`
	// DaysOfMonth is the unique ascending matched days of the month.
	DaysOfMonth []int `json:"daysOfMonth"`
	// Months is the unique ascending matched months.
	Months []int `json:"months"`
	// DaysOfWeek is the unique ascending matched cron weekdays, Sunday 0
	// through Saturday 6.
	DaysOfWeek []int `json:"daysOfWeek"`
	// DayOfMonthStar reports whether the day-of-month field text starts with
	// `*` (Vixie DOM_STAR).
	DayOfMonthStar bool `json:"dayOfMonthStar"`
	// DayOfWeekStar reports whether the day-of-week field text starts with `*`
	// (Vixie DOW_STAR).
	DayOfWeekStar bool `json:"dayOfWeekStar"`
}

func (f CronFields) clone() CronFields {
	f.Minutes = slices.Clone(f.Minutes)
	f.Hours = slices.Clone(f.Hours)
	f.DaysOfMonth = slices.Clone(f.DaysOfMonth)
	f.Months = slices.Clone(f.Months)
	f.DaysOfWeek = slices.Clone(f.DaysOfWeek)
	return f
}

// parseCronExpression parses and canonicalizes one strict five-field cron
// expression.
func parseCronExpression(expression string) CronFields {
	if expression == "" || jsTrim(expression) != expression {
		panic(inputError(RecurrenceSyntax, "cron.expression must be a non-empty trimmed string."))
	}
	fields := strings.FieldsFunc(expression, jsIsSpace)
	if len(fields) != 5 {
		panic(inputError(RecurrenceSyntax, "cron.expression must contain exactly five whitespace-separated fields: "+
			"minute hour day-of-month month day-of-week."))
	}
	var parsed [5]parsedCronField
	canonical := make([]string, 5)
	for index, field := range fields {
		parsed[index] = parseCronField(field, cronFields[index])
		canonical[index] = parsed[index].canonical
	}
	return CronFields{
		Expression:     strings.Join(canonical, " "),
		Minutes:        parsed[0].values,
		Hours:          parsed[1].values,
		DaysOfMonth:    parsed[2].values,
		Months:         parsed[3].values,
		DaysOfWeek:     parsed[4].values,
		DayOfMonthStar: parsed[2].star,
		DayOfWeekStar:  parsed[4].star,
	}
}

// cronMatcher is the local-date predicate of one parsed cron rule under Vixie
// day-of-month/day-of-week semantics.
type cronMatcher struct {
	months, daysOfMonth, daysOfWeek [32]bool
	restricted                      bool
}

func newCronMatcher(parsed CronFields) *cronMatcher {
	m := &cronMatcher{restricted: !parsed.DayOfMonthStar && !parsed.DayOfWeekStar}
	for _, v := range parsed.Months {
		m.months[v] = true
	}
	for _, v := range parsed.DaysOfMonth {
		m.daysOfMonth[v] = true
	}
	for _, v := range parsed.DaysOfWeek {
		m.daysOfWeek[v] = true
	}
	return m
}

// matches reports whether one local date matches. When either day field text
// starts with `*`, a date must satisfy BOTH fields; only when neither does
// either field matching suffices.
func (m *cronMatcher) matches(day int64) bool {
	_, month, dayOfMonth := civilFromDays(day)
	if !m.months[month] {
		return false
	}
	byMonthDay := m.daysOfMonth[dayOfMonth]
	byWeekDay := m.daysOfWeek[isoWeekday(day)%7]
	if m.restricted {
		return byMonthDay || byWeekDay
	}
	return byMonthDay && byWeekDay
}

// cronTimes enumerates local minutes of day, ascending or descending.
func cronTimes(parsed CronFields, reverse bool) []int {
	times := make([]int, 0, len(parsed.Hours)*len(parsed.Minutes))
	for _, hour := range parsed.Hours {
		for _, minute := range parsed.Minutes {
			times = append(times, hour*60+minute)
		}
	}
	if reverse {
		slices.Reverse(times)
	}
	return times
}

// addYears is Temporal PlainDate#add({ years }) with the default constrain
// overflow.
func addYears(day int64, years int64) int64 {
	y, m, d := civilFromDays(day)
	y += years
	d = min(d, daysInMonth(y, m))
	return daysFromCivil(y, m, d)
}

// firstOfNextMonth is `date.add({ months: 1 }).with({ day: 1 })`.
func firstOfNextMonth(day int64) int64 {
	y, m, _ := civilFromDays(day)
	if m == 12 {
		return daysFromCivil(y+1, 1, 1)
	}
	return daysFromCivil(y, m+1, 1)
}

// lastOfPreviousMonth is `date.with({ day: 1 }).subtract({ days: 1 })`.
func lastOfPreviousMonth(day int64) int64 {
	y, m, _ := civilFromDays(day)
	return daysFromCivil(y, m, 1) - 1
}

func monthOfDay(day int64) int64 {
	_, m, _ := civilFromDays(day)
	return m
}

// nextCronTarget finds the first strictly future cron occurrence without
// leaving the four-digit UTC year range, stopping at CronSearchHorizonYears
// past the floor date when that horizon precedes the four-digit ceiling.
func nextCronTarget(parsed CronFields, loc *stdtime.Location, floor int64) (string, bool) {
	matcher := newCronMatcher(parsed)
	floorWall := floor + offsetMillis(loc, floor)
	firstDate := floorDiv(floorWall, msPerDay)
	date := firstDate
	// The floor's own local wall clock, so the first date converts only
	// candidates that can exceed it instead of its whole day of times.
	floorMinute := int(floorDiv(floorWall-firstDate*msPerDay, msPerMinute))
	ceiling := floorDiv(MaxFourDigitYearMS, msPerDay) + 1
	horizon := addYears(date, CronSearchHorizonYears)
	lastDate := min(horizon, ceiling)
	times := cronTimes(parsed, false)
	for date <= lastDate {
		if !matcher.months[monthOfDay(date)] {
			date = firstOfNextMonth(date)
			continue
		}
		if matcher.matches(date) {
			for _, minute := range times {
				if date == firstDate && minute < floorMinute {
					continue
				}
				target, ok := resolveWall(loc, date*msPerDay+int64(minute)*msPerMinute)
				if !ok {
					continue
				}
				if target > MaxFourDigitYearMS {
					return "", false
				}
				if target >= MinFourDigitYearMS && target > floor {
					return isoString(target), true
				}
			}
		}
		date++
	}
	return "", false
}

// latestCronOccurrence finds the latest matching cron occurrence at or before
// a decision without leaving the committed floor; it answers the committed
// target when no local occurrence is representable.
func latestCronOccurrence(parsed CronFields, loc *stdtime.Location, decision, savedTarget int64) int64 {
	matcher := newCronMatcher(parsed)
	// Offsets are less than 24 hours; a date-line rollback can make a due local
	// date later than the UTC decision date, which is why the walk starts one
	// day after it.
	date := floorDiv(decision, msPerDay) + 1
	// The floor is an instant: the earliest local date the walk may reach is
	// the one holding it in the rule's own zone.
	floorDate := localDay(loc, MinFourDigitYearMS)
	horizon := addYears(date, -CronSearchHorizonYears)
	firstDate := max(horizon, floorDate)
	forward := cronTimes(parsed, false)
	reverse := cronTimes(parsed, true)
	for date >= firstDate {
		if !matcher.months[monthOfDay(date)] {
			date = lastOfPreviousMonth(date)
			continue
		}
		if matcher.matches(date) {
			// One conversion of the date's earliest wall clock decides whether
			// the whole date lies beyond the decision.
			earliest, found := int64(0), false
			for _, minute := range forward {
				earliest, found = resolveWall(loc, date*msPerDay+int64(minute)*msPerMinute)
				if found {
					break
				}
			}
			if found && earliest > decision {
				date--
				continue
			}
			for _, minute := range reverse {
				candidate, ok := resolveWall(loc, date*msPerDay+int64(minute)*msPerMinute)
				if !ok || candidate > decision || candidate < MinFourDigitYearMS {
					continue
				}
				// A committed target remains due even if current tzdata places
				// the rule before it.
				return max(candidate, savedTarget)
			}
		}
		date--
	}
	return savedTarget
}

// Cron is a parsed Cron value; expression and zone stay authoritative
// independently of any task. Values are immutable.
type Cron struct {
	parsed   CronFields
	timeZone string
	loc      *stdtime.Location
}

// ParseCron parses one five-field expression and its explicit IANA zone
// (DSH Cron.parse): five numeric Cron fields with Vixie day matching, and UTC
// or an IANA Area/Location zone. It answers a syntax or zone refusal without
// task policy.
func ParseCron(expression, timeZone string) RecurrenceResult[*Cron] {
	return parseRecurrence(func() *Cron {
		parsed := parseCronExpression(expression)
		zone := CanonicalizeTimeZone(timeZone)
		if zone.Kind == KindRejected {
			panic(&recurrenceInputError{reason: RecurrenceTimeZone,
				message: "Cron requires a valid UTC or IANA Area/Location zone.", cause: zone})
		}
		loc, err := loadLocation(zone.TimeZone)
		if err != nil {
			panic(err)
		}
		return &Cron{parsed: parsed, timeZone: zone.TimeZone, loc: loc}
	})
}

// TimeZone is the canonical zone interpreting the rule's local times.
func (c *Cron) TimeZone() string { return c.timeZone }

// Fields is the matched fields and canonical text for consumers such as rule
// descriptions (a copy).
func (c *Cron) Fields() CronFields { return c.parsed.clone() }

// Expression is the canonical five-field expression, preserving Vixie star
// semantics.
func (c *Cron) Expression() string { return c.parsed.Expression }

// Next answers the first strictly future occurrence after a representable
// epoch, skipping gaps and choosing the earlier overlap. The boolean is false
// at exhaustion of the bounded search; the error is a *RangeError when after
// is not a four-digit-year instant.
func (c *Cron) Next(after int64) (string, bool, error) {
	if !IsFourDigitYearInstant(after) {
		return "", false, &RangeError{Message: "Cron lower bound must be a four-digit-year instant"}
	}
	next, ok := nextCronTarget(c.parsed, c.loc, after)
	return next, ok, nil
}

// Resolve answers the latest due occurrence and first future occurrence,
// without replaying a backlog. scheduledAt is the canonical four-digit-year
// UTC occurrence with milliseconds; acceptedAt is the representable decision
// time at or after it. The error is a *RangeError when either instant is
// invalid or the decision precedes the committed occurrence.
func (c *Cron) Resolve(scheduledAt string, acceptedAt int64) (RecurrenceOccurrence, error) {
	savedTarget, err := recurrenceDecision(scheduledAt, acceptedAt)
	if err != nil {
		return RecurrenceOccurrence{}, err
	}
	occurrence := RecurrenceOccurrence{OccurrenceAt: isoString(latestCronOccurrence(c.parsed, c.loc, acceptedAt, savedTarget))}
	if next, ok, _ := c.Next(acceptedAt); ok {
		occurrence.NextScheduledAt = next
	}
	return occurrence, nil
}
