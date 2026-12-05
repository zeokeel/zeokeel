// Port of the recurrence-library half that DSH packages/util/time/src/rrule.ts
// delegates to: the `rrule` npm package v2.8.1 (dist/esm/iter/index.js,
// iter/poslist.js, iterinfo/{index,yearinfo,monthinfo}.js, datetime.js,
// parseoptions.js, masks.js) — itself a port of python-dateutil's rrule.
//
// Only what DSH drives is ported: `rrulestr('DTSTART:<basic>Z\nRRULE:…').all(cb)`
// and `.after(dt, true)` over UTC-shaped wall times, without COUNT, UNTIL,
// TZID, BYEASTER or SECONDLY (DSH strips or refuses them first). Wall times
// are UTC-shaped epoch milliseconds; the library's quirks are kept where DSH
// can observe them.

package time

import (
	"slices"
	"strconv"
	"strings"
)

// libFrequency is rrule's Frequency enum; the ordering matters.
type libFrequency int

const (
	libYearly libFrequency = iota
	libMonthly
	libWeekly
	libDaily
	libHourly
	libMinutely
)

const libMaxYear = 9999

// libRule is rrule's parsed options for one enumeration (parseOptions).
type libRule struct {
	freq        libFrequency
	interval    int64
	wkst        int
	bymonth     []int
	byweekno    []int
	byyearday   []int
	bymonthday  []int
	bynmonthday []int
	byweekday   []int
	bynweekday  [][2]int
	byhour      []int
	byminute    []int
	bysecond    []int
	bysetpos    []int
	// byhourSet etc. answer `includes` for the advancing loops.
	byhourSet, byminuteSet [60]bool
}

var libFrequencies = map[string]libFrequency{
	"YEARLY": libYearly, "MONTHLY": libMonthly, "WEEKLY": libWeekly,
	"DAILY": libDaily, "HOURLY": libHourly, "MINUTELY": libMinutely,
}

// newLibRule is rrulestr + parseOptions for one validated RRULE part list and
// a DTSTART wall time.
func newLibRule(parts []rulePart, dtstart int64) *libRule {
	r := &libRule{wkst: 0}
	var byweekdayText string
	hasByweekday := false
	numbers := func(text string) []int {
		var out []int
		for _, item := range strings.Split(text, ",") {
			v, _ := strconv.Atoi(strings.TrimPrefix(item, "+"))
			out = append(out, v)
		}
		return out
	}
	var bymonthday []int
	hasBymonthday := false
	for _, part := range parts {
		switch part.key {
		case "FREQ":
			r.freq = libFrequencies[part.text]
		case "INTERVAL":
			v, _ := strconv.ParseInt(part.text, 10, 64)
			r.interval = v
		case "WKST":
			r.wkst = slices.Index(rruleWeekdays, part.text)
		case "BYMONTH":
			r.bymonth = numbers(part.text)
		case "BYWEEKNO":
			r.byweekno = numbers(part.text)
		case "BYYEARDAY":
			r.byyearday = numbers(part.text)
		case "BYMONTHDAY":
			bymonthday, hasBymonthday = numbers(part.text), true
		case "BYHOUR":
			r.byhour = numbers(part.text)
		case "BYMINUTE":
			r.byminute = numbers(part.text)
		case "BYSECOND":
			r.bysecond = numbers(part.text)
		case "BYSETPOS":
			r.bysetpos = numbers(part.text)
		case "BYDAY":
			byweekdayText, hasByweekday = part.text, true
		}
	}
	if r.interval == 0 {
		r.interval = 1
	}
	day := floorDiv(dtstart, msPerDay)
	_, startMonth, startDay := civilFromDays(day)
	if len(r.byweekno) == 0 && len(r.byyearday) == 0 && !hasBymonthday && !hasByweekday {
		switch r.freq {
		case libYearly:
			if len(r.bymonth) == 0 {
				r.bymonth = []int{int(startMonth)}
			}
			bymonthday, hasBymonthday = []int{int(startDay)}, true
		case libMonthly:
			bymonthday, hasBymonthday = []int{int(startDay)}, true
		case libWeekly:
			r.byweekday = []int{mondayWeekday(day)}
		}
	}
	for _, v := range bymonthday {
		if v > 0 {
			r.bymonthday = append(r.bymonthday, v)
		} else if v < 0 {
			r.bynmonthday = append(r.bynmonthday, v)
		}
	}
	if hasByweekday {
		for _, selector := range strings.Split(byweekdayText, ",") {
			wday := slices.Index(rruleWeekdays, selector[len(selector)-2:])
			n, _ := strconv.Atoi(strings.TrimPrefix(selector[:len(selector)-2], "+"))
			if n == 0 || r.freq > libMonthly {
				r.byweekday = append(r.byweekday, wday)
			} else {
				r.bynweekday = append(r.bynweekday, [2]int{wday, n})
			}
		}
	}
	tod := dtstart - day*msPerDay
	if r.byhour == nil && r.freq < libHourly {
		r.byhour = []int{int(tod / msPerHour)}
	}
	if r.byminute == nil && r.freq < libMinutely {
		r.byminute = []int{int(tod % msPerHour / msPerMinute)}
	}
	if r.bysecond == nil {
		r.bysecond = []int{int(tod % msPerMinute / msPerSecond)}
	}
	for _, h := range r.byhour {
		r.byhourSet[h] = true
	}
	for _, m := range r.byminute {
		r.byminuteSet[m] = true
	}
	return r
}

// Year masks (masks.js); every mask is 7 days longer to handle cross-year
// weekly periods.
var (
	m365Mask, m366Mask         []int
	mday365Mask, mday366Mask   []int
	nmday365Mask, nmday366Mask []int
	wdayMask                   []int
	m365Range                  = []int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334, 365}
	m366Range                  = []int{0, 31, 60, 91, 121, 152, 182, 213, 244, 274, 305, 335, 366}
)

func init() {
	build := func(february int) (months, days, negative []int) {
		lengths := []int{31, february, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
		for index, length := range lengths {
			for d := 1; d <= length; d++ {
				months = append(months, index+1)
				days = append(days, d)
				negative = append(negative, d-length-1)
			}
		}
		for d := 1; d <= 7; d++ {
			months = append(months, 1)
			days = append(days, d)
			negative = append(negative, d-32)
		}
		return months, days, negative
	}
	m365Mask, mday365Mask, nmday365Mask = build(28)
	m366Mask, mday366Mask, nmday366Mask = build(29)
	for i := 0; i < 55*7; i++ {
		wdayMask = append(wdayMask, i%7)
	}
}

// libYearInfo is rebuildYear's result for one year.
type libYearInfo struct {
	year        int64
	yearlen     int
	nextyearlen int
	yearordinal int64
	mmask       []int
	mdaymask    []int
	nmdaymask   []int
	wdaymask    []int
	mrange      []int
	wnomask     []bool
}

func yearLength(year int64) int {
	if isLeapYear(year) {
		return 366
	}
	return 365
}

// rebuildYear is iterinfo/yearinfo.js.
func (r *libRule) rebuildYear(year int64) *libYearInfo {
	firstyday := daysFromCivil(year, 1, 1)
	yearweekday := mondayWeekday(firstyday)
	info := &libYearInfo{
		year:        year,
		yearlen:     yearLength(year),
		nextyearlen: yearLength(year + 1),
		yearordinal: firstyday,
		wdaymask:    wdayMask[yearweekday:],
	}
	if info.yearlen == 365 {
		info.mmask, info.mdaymask, info.nmdaymask, info.mrange = m365Mask, mday365Mask, nmday365Mask, m365Range
	} else {
		info.mmask, info.mdaymask, info.nmdaymask, info.mrange = m366Mask, mday366Mask, nmday366Mask, m366Range
	}
	if len(r.byweekno) == 0 {
		return info
	}
	yearlen := info.yearlen
	// JS grows the array on out-of-range writes; reads stay below yearlen+7.
	info.wnomask = make([]bool, yearlen+16)
	wkst := r.wkst
	firstwkst := int(floorMod(int64(7-yearweekday+wkst), 7))
	no1wkst := firstwkst
	var wyearlen int
	if no1wkst >= 4 {
		no1wkst = 0
		wyearlen = yearlen + int(floorMod(int64(yearweekday-wkst), 7))
	} else {
		wyearlen = yearlen - no1wkst
	}
	numweeks := wyearlen/7 + (wyearlen%7)/4
	mark := func(i int) {
		for k := 0; k < 7; k++ {
			info.wnomask[i] = true
			i++
			if info.wdaymask[i] == wkst {
				break
			}
		}
	}
	for _, value := range r.byweekno {
		n := value
		if n < 0 {
			n += numweeks + 1
		}
		if !(n > 0 && n <= numweeks) {
			continue
		}
		var i int
		if n > 1 {
			i = no1wkst + (n-1)*7
			if no1wkst != firstwkst {
				i -= 7 - firstwkst
			}
		} else {
			i = no1wkst
		}
		mark(i)
	}
	if slices.Contains(r.byweekno, 1) {
		// Check week number 1 of next year as well.
		i := no1wkst + numweeks*7
		if no1wkst != firstwkst {
			i -= 7 - firstwkst
		}
		if i < yearlen {
			mark(i)
		}
	}
	if no1wkst != 0 {
		// Check last week number of last year as well.
		var lnumweeks int
		if !slices.Contains(r.byweekno, -1) {
			lyearweekday := mondayWeekday(daysFromCivil(year-1, 1, 1))
			lno1wkst := int(floorMod(int64(7-lyearweekday+wkst), 7))
			lyearlen := yearLength(year - 1)
			var weekst int
			if lno1wkst >= 4 {
				weekst = lyearlen + int(floorMod(int64(lyearweekday-wkst), 7))
			} else {
				// The library (like dateutil) uses this year's length here.
				weekst = yearlen - no1wkst
			}
			lnumweeks = 52 + (weekst%7)/4
		} else {
			lnumweeks = -1
		}
		if slices.Contains(r.byweekno, lnumweeks) {
			for i := 0; i < no1wkst; i++ {
				info.wnomask[i] = true
			}
		}
	}
	return info
}

// rebuildMonth is iterinfo/monthinfo.js: the ordinal-weekday mask, or nil
// when the frequency has no month or year ranges.
func (r *libRule) rebuildMonth(info *libYearInfo, month int64) []bool {
	var ranges [][2]int
	switch r.freq {
	case libYearly:
		if len(r.bymonth) == 0 {
			ranges = [][2]int{{0, info.yearlen}}
		} else {
			for _, m := range r.bymonth {
				ranges = append(ranges, [2]int{info.mrange[m-1], info.mrange[m]})
			}
		}
	case libMonthly:
		ranges = [][2]int{{info.mrange[month-1], info.mrange[month]}}
	}
	if len(ranges) == 0 {
		return nil
	}
	mask := make([]bool, info.yearlen)
	for _, rang := range ranges {
		first, last := rang[0], rang[1]-1
		for _, selector := range r.bynweekday {
			wday, n := selector[0], selector[1]
			var i int
			if n < 0 {
				i = last + (n+1)*7
				if i < 0 || i >= len(info.wdaymask) {
					continue // the library reads undefined and compares NaN
				}
				i -= int(floorMod(int64(info.wdaymask[i]-wday), 7))
			} else {
				i = first + (n-1)*7
				if i < 0 || i >= len(info.wdaymask) {
					continue
				}
				i += int(floorMod(int64(7-info.wdaymask[i]+wday), 7))
			}
			if first <= i && i <= last {
				mask[i] = true
			}
		}
	}
	return mask
}

// libIterInfo is iterinfo/index.js with its dayset buffer.
type libIterInfo struct {
	rule      *libRule
	year      *libYearInfo
	nwdaymask []bool
	lastyear  int64
	lastmonth int64
	hasMonth  bool
	dayset    []int
}

func (ii *libIterInfo) rebuild(year, month int64) {
	if ii.year == nil || ii.year.year != year {
		ii.year = ii.rule.rebuildYear(year)
	}
	if len(ii.rule.bynweekday) > 0 && (!ii.hasMonth || month != ii.lastmonth || year != ii.lastyear) {
		ii.nwdaymask = ii.rule.rebuildMonth(ii.year, month)
		ii.lastyear, ii.lastmonth, ii.hasMonth = year, month, true
	}
}

// getdayset fills the present days of the current period and answers its
// [start, end) range; absent days are -1.
func (ii *libIterInfo) getdayset(c *libCounter) (int, int) {
	info := ii.year
	if cap(ii.dayset) < 366+8 {
		ii.dayset = make([]int, 366+8)
	}
	set := ii.dayset[:info.yearlen+7]
	var start, end int
	switch ii.rule.freq {
	case libYearly:
		start, end = 0, info.yearlen
	case libMonthly:
		start, end = info.mrange[c.month-1], info.mrange[c.month]
	case libWeekly:
		i := int(daysFromCivil(c.year, c.month, c.day) - info.yearordinal)
		start = i
		for j := 0; j < 7; j++ {
			set[i] = i
			i++
			if info.wdaymask[i] == ii.rule.wkst {
				break
			}
		}
		return start, i
	default:
		i := int(daysFromCivil(c.year, c.month, c.day) - info.yearordinal)
		start, end = i, i+1
	}
	for i := start; i < end; i++ {
		set[i] = i
	}
	return start, end
}

// isFiltered is iter/index.js isFiltered.
func (ii *libIterInfo) isFiltered(currentDay int) bool {
	r, info := ii.rule, ii.year
	if len(r.bymonth) > 0 && !slices.Contains(r.bymonth, info.mmask[currentDay]) {
		return true
	}
	if len(r.byweekno) > 0 && !info.wnomask[currentDay] {
		return true
	}
	if len(r.byweekday) > 0 && !slices.Contains(r.byweekday, info.wdaymask[currentDay]) {
		return true
	}
	if len(ii.nwdaymask) > 0 && (currentDay >= len(ii.nwdaymask) || !ii.nwdaymask[currentDay]) {
		return true
	}
	if (len(r.bymonthday) > 0 || len(r.bynmonthday) > 0) &&
		!slices.Contains(r.bymonthday, info.mdaymask[currentDay]) &&
		!slices.Contains(r.bynmonthday, info.nmdaymask[currentDay]) {
		return true
	}
	if len(r.byyearday) > 0 {
		if currentDay < info.yearlen {
			return !slices.Contains(r.byyearday, currentDay+1) && !slices.Contains(r.byyearday, -info.yearlen+currentDay)
		}
		return !slices.Contains(r.byyearday, currentDay+1-info.yearlen) &&
			!slices.Contains(r.byyearday, -info.nextyearlen+currentDay-info.yearlen)
	}
	return false
}

// libCounter is datetime.js DateTime: the period counter.
type libCounter struct {
	year, month, day, hour, minute, second int64
}

func (c *libCounter) weekday() int {
	return mondayWeekday(daysFromCivil(c.year, c.month, c.day))
}

func (c *libCounter) fixDay() {
	if c.day <= 28 {
		return
	}
	days := daysInMonth(c.year, c.month)
	if c.day <= days {
		return
	}
	for c.day > days {
		c.day -= days
		c.month++
		if c.month == 13 {
			c.month = 1
			c.year++
			if c.year > libMaxYear {
				return
			}
		}
		days = daysInMonth(c.year, c.month)
	}
}

func (c *libCounter) addDaily(days int64) {
	c.day += days
	c.fixDay()
}

func (c *libCounter) addHours(hours int64, filtered bool, r *libRule) {
	if filtered {
		c.hour += (23 - c.hour) / hours * hours
	}
	for {
		c.hour += hours
		if dayDiv := floorDiv(c.hour, 24); dayDiv != 0 {
			c.hour = floorMod(c.hour, 24)
			c.addDaily(dayDiv)
		}
		if len(r.byhour) == 0 || r.byhourSet[c.hour] {
			break
		}
	}
}

func (c *libCounter) addMinutes(minutes int64, filtered bool, r *libRule) {
	if filtered {
		c.minute += (1439 - (c.hour*60 + c.minute)) / minutes * minutes
	}
	for {
		c.minute += minutes
		if hourDiv := floorDiv(c.minute, 60); hourDiv != 0 {
			c.minute = floorMod(c.minute, 60)
			c.addHours(hourDiv, false, r)
		}
		if (len(r.byhour) == 0 || r.byhourSet[c.hour]) && (len(r.byminute) == 0 || r.byminuteSet[c.minute]) {
			break
		}
	}
}

func (c *libCounter) add(r *libRule, filtered bool) {
	switch r.freq {
	case libYearly:
		c.year += r.interval
	case libMonthly:
		c.month += r.interval
		if c.month > 12 {
			yearDiv := floorDiv(c.month, 12)
			c.month = floorMod(c.month, 12)
			c.year += yearDiv
			if c.month == 0 {
				c.month = 12
				c.year--
			}
		}
	case libWeekly:
		wd := int64(c.weekday())
		wkst := int64(r.wkst)
		if wkst > wd {
			c.day += -(wd + 1 + (6 - wkst)) + r.interval*7
		} else {
			c.day += -(wd - wkst) + r.interval*7
		}
		c.fixDay()
	case libDaily:
		c.addDaily(r.interval)
	case libHourly:
		c.addHours(r.interval, filtered, r)
	case libMinutely:
		c.addMinutes(r.interval, filtered, r)
	}
}

// timeset answers the times of day (milliseconds) of one period.
func (r *libRule) gettimeset(hour, minute int64) []int64 {
	var set []int64
	switch r.freq {
	case libHourly:
		for _, m := range r.byminute {
			for _, s := range r.bysecond {
				set = append(set, hour*msPerHour+int64(m)*msPerMinute+int64(s)*msPerSecond)
			}
		}
	case libMinutely:
		for _, s := range r.bysecond {
			set = append(set, hour*msPerHour+minute*msPerMinute+int64(s)*msPerSecond)
		}
	}
	slices.Sort(set)
	return set
}

// makeTimeset is iter/index.js makeTimeset; buildTimeset keeps list order.
func (r *libRule) makeTimeset(c *libCounter) []int64 {
	if r.freq < libHourly {
		var set []int64
		for _, h := range r.byhour {
			for _, m := range r.byminute {
				for _, s := range r.bysecond {
					set = append(set, int64(h)*msPerHour+int64(m)*msPerMinute+int64(s)*msPerSecond)
				}
			}
		}
		return set
	}
	if (len(r.byhour) > 0 && !r.byhourSet[c.hour]) ||
		(r.freq >= libMinutely && len(r.byminute) > 0 && !r.byminuteSet[c.minute]) {
		return nil
	}
	return r.gettimeset(c.hour, c.minute)
}

// iterate is iter/index.js iter with a CallbackIterResult('all'): it calls
// accept with each wall time at or after dtstart until accept answers false.
func (r *libRule) iterate(dtstart int64, accept func(wall int64) bool) {
	if r.interval == 0 {
		return
	}
	day := floorDiv(dtstart, msPerDay)
	tod := dtstart - day*msPerDay
	y, m, d := civilFromDays(day)
	c := &libCounter{year: y, month: m, day: d, hour: tod / msPerHour, minute: tod % msPerHour / msPerMinute,
		second: tod % msPerMinute / msPerSecond}
	ii := &libIterInfo{rule: r}
	ii.rebuild(c.year, c.month)
	timeset := r.makeTimeset(c)
	var present []int
	for {
		start, end := ii.getdayset(c)
		set := ii.dayset
		filtered := false
		for counter := start; counter < end; counter++ {
			filtered = ii.isFiltered(set[counter])
			if filtered {
				set[set[counter]] = -1
			}
		}
		if len(r.bysetpos) > 0 {
			present = present[:0]
			for k := start; k < end; k++ {
				if set[k] >= 0 {
					present = append(present, set[k])
				}
			}
			for _, res := range buildPoslist(r.bysetpos, timeset, present, ii.year.yearordinal) {
				if res >= dtstart && !accept(res) {
					return
				}
			}
		} else {
			for j := start; j < end; j++ {
				if set[j] < 0 {
					continue
				}
				date := (ii.year.yearordinal + int64(set[j])) * msPerDay
				for _, t := range timeset {
					if res := date + t; res >= dtstart && !accept(res) {
						return
					}
				}
			}
		}
		c.add(r, filtered)
		if c.year > libMaxYear {
			return
		}
		if r.freq >= libHourly {
			timeset = r.gettimeset(c.hour, c.minute)
		}
		ii.rebuild(c.year, c.month)
	}
}

// buildPoslist is iter/poslist.js. Positions that select no day produce an
// Invalid Date in the library, which never passes `res >= dtstart`; they are
// dropped here. Duplicates are kept, as the library's identity-based
// `includes` never matches.
func buildPoslist(bysetpos []int, timeset []int64, present []int, yearordinal int64) []int64 {
	n := len(timeset)
	if n == 0 {
		return nil
	}
	poslist := make([]int64, 0, len(bysetpos))
	for _, pos := range bysetpos {
		var daypos, timepos int
		if pos < 0 {
			daypos = int(floorDiv(int64(pos), int64(n)))
			timepos = int(floorMod(int64(pos), int64(n)))
		} else {
			daypos = int(floorDiv(int64(pos-1), int64(n)))
			timepos = int(floorMod(int64(pos-1), int64(n)))
		}
		var index int
		if daypos < 0 {
			// tmp.slice(daypos)[0]: a slice longer than the list starts at 0.
			index = max(len(present)+daypos, 0)
		} else {
			index = daypos
		}
		if index >= len(present) {
			continue
		}
		poslist = append(poslist, (yearordinal+int64(present[index]))*msPerDay+timeset[timepos])
	}
	slices.Sort(poslist)
	return poslist
}

// after is RRule#after(dt, true): the first wall time at or after dt.
func (r *libRule) after(dtstart, dt int64) (int64, bool) {
	found, ok := int64(0), false
	r.iterate(dtstart, func(wall int64) bool {
		if wall < dt {
			return true
		}
		found, ok = wall, true
		return false
	})
	return found, ok
}
