// Port of DSH packages/util/time/src/instant.ts.
//
// Strict instant and local-calendar vocabulary for the boundaries that accept
// a wall-clock selector. Every entry that reads untrusted text answers a
// discriminated result instead of failing: the library carries no failure
// vocabulary, and each caller maps a reason onto its own domain code and
// diagnostic. ResolveLocalInstant answers a *RangeError when a caller violates
// its precondition — an unknown zone, or calendar fields naming a value the
// calendar does not have.

package time

import (
	"regexp"
	"strconv"
	"strings"
)

// MinFourDigitYearMS is the inclusive lower epoch-millisecond bound of a
// four-digit-year RFC 3339 UTC instant (0001-01-01T00:00:00.000Z).
const MinFourDigitYearMS int64 = -62135596800000

// MaxFourDigitYearMS is the inclusive upper epoch-millisecond bound of a
// four-digit-year RFC 3339 UTC instant (9999-12-31T23:59:59.999Z).
const MaxFourDigitYearMS int64 = 253402300799999

// utcInstant is the canonical four-digit-year RFC 3339 UTC instant with
// mandatory milliseconds. DSH's `(?!0000)` lookahead is checked separately
// (RE2 has no lookahead).
var utcInstant = regexp.MustCompile(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d\.\d{3}Z$`)

// offsetInstant is an RFC 3339 instant with mandatory date, time, and explicit
// zone; the fraction is optional.
var offsetInstant = regexp.MustCompile(`^(?P<year>\d{4})-(?P<month>\d{2})-(?P<day>\d{2})` +
	`T(?P<hour>\d{2}):(?P<minute>\d{2}):(?P<second>\d{2})` +
	`(?:\.(?P<fraction>\d{1,3}))?(?P<zone>Z|(?P<sign>[+-])` +
	`(?P<offsetHour>\d{2}):(?P<offsetMinute>\d{2}))$`)

// localDate is a four-digit ISO calendar date.
var localDatePattern = regexp.MustCompile(`^(?P<year>\d{4})-(?P<month>\d{2})-(?P<day>\d{2})$`)

// localTime is a local wall-clock time with optional one-to-three digit
// fractional seconds.
var localTimePattern = regexp.MustCompile(`^(?P<hour>\d{2}):(?P<minute>\d{2}):(?P<second>\d{2})(?:\.(?P<fraction>\d{1,3}))?$`)

// ianaTimeZone is the strict browser-zone profile: UTC or an IANA
// Area/Location-style identifier.
var ianaTimeZone = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+.-]*(?:/[A-Za-z0-9_+.-]+)+$`)

// LocalCalendarTime is the exact calendar fields of one local wall-clock value.
type LocalCalendarTime struct {
	// Year of the calendar date. ParseLocalCalendar rejects year 0 in untrusted
	// text; ResolveLocalInstant accepts any year a real date carries.
	Year int `json:"year"`
	// Month from 1 through 12.
	Month int `json:"month"`
	// Day of month from 1 through the month's length.
	Day int `json:"day"`
	// Hour from 0 through 23.
	Hour int `json:"hour"`
	// Minute from 0 through 59.
	Minute int `json:"minute"`
	// Second from 0 through 59; leap seconds are rejected.
	Second int `json:"second"`
	// Millisecond from 0 through 999.
	Millisecond int `json:"millisecond"`
}

// InstantRejection says why an RFC 3339 instant string is unusable.
type InstantRejection string

// Instant rejections.
const (
	InstantNotRFC3339 InstantRejection = "not_rfc3339"
	// InstantOutOfRange is a field outside its calendar range: year 0, or an
	// hour, minute, or second above its maximum.
	InstantOutOfRange           InstantRejection = "out_of_range"
	InstantNotACalendarDate     InstantRejection = "not_a_calendar_date"
	InstantInvalidNumericOffset InstantRejection = "invalid_numeric_offset"
)

// LocalCalendarRejection says why a local calendar selector is unusable.
type LocalCalendarRejection string

// Local calendar rejections.
const (
	LocalCalendarMalformed        LocalCalendarRejection = "malformed"
	LocalCalendarOutOfRange       LocalCalendarRejection = "out_of_range"
	LocalCalendarNotACalendarDate LocalCalendarRejection = "not_a_calendar_date"
)

// TimeZoneRejection says why one IANA zone selector is unusable.
type TimeZoneRejection string

// Time zone rejections.
const (
	TimeZoneBlank             TimeZoneRejection = "blank"
	TimeZonePadded            TimeZoneRejection = "padded"
	TimeZoneNotAreaLocation   TimeZoneRejection = "not_area_location"
	TimeZoneUnsupported       TimeZoneRejection = "unsupported"
	TimeZoneNotCanonicalShape TimeZoneRejection = "not_canonical_shape"
)

// InstantResult is the discriminated result of parsing one RFC 3339 instant
// string: Kind is KindAccepted with Epoch, or KindRejected with Reason.
type InstantResult struct {
	Kind   string           `json:"kind"`
	Epoch  int64            `json:"epoch,omitempty"`
	Reason InstantRejection `json:"reason,omitempty"`
}

// LocalCalendarResult is the discriminated result of parsing one local
// calendar selector: Kind is KindAccepted with Time, or KindRejected with
// Reason.
type LocalCalendarResult struct {
	Kind   string                 `json:"kind"`
	Time   *LocalCalendarTime     `json:"time,omitempty"`
	Reason LocalCalendarRejection `json:"reason,omitempty"`
}

// TimeZoneResult is the discriminated result of resolving one raw IANA zone
// selector: Kind is KindAccepted with TimeZone, or KindRejected with Reason.
type TimeZoneResult struct {
	Kind     string            `json:"kind"`
	TimeZone string            `json:"timeZone,omitempty"`
	Reason   TimeZoneRejection `json:"reason,omitempty"`
	// Cause is the platform error caught while resolving the name; present when
	// the platform refused a well-formed one.
	Cause error `json:"-"`
}

func instantRejected(reason InstantRejection) InstantResult {
	return InstantResult{Kind: KindRejected, Reason: reason}
}

func calendarRejected(reason LocalCalendarRejection) LocalCalendarResult {
	return LocalCalendarResult{Kind: KindRejected, Reason: reason}
}

func zoneRejected(reason TimeZoneRejection) TimeZoneResult {
	return TimeZoneResult{Kind: KindRejected, Reason: reason}
}

// groups reads the named groups of one match.
func groups(pattern *regexp.Regexp, value string) map[string]string {
	match := pattern.FindStringSubmatch(value)
	if match == nil {
		return nil
	}
	out := map[string]string{}
	for index, name := range pattern.SubexpNames() {
		if name != "" && match[index] != "" {
			out[name] = match[index]
		}
	}
	return out
}

func groupNumber(values map[string]string, name string) int {
	n, _ := strconv.Atoi(values[name])
	return n
}

// fractionalMilliseconds normalizes an optional one-to-three digit fractional
// second to milliseconds.
func fractionalMilliseconds(value string) int {
	if value == "" {
		return 0
	}
	n, _ := strconv.Atoi(value + strings.Repeat("0", 3-len(value)))
	return n
}

// inFourDigitYearRange reports whether an epoch is inside the four-digit-year
// range.
func inFourDigitYearRange(epoch int64) bool {
	return epoch >= MinFourDigitYearMS && epoch <= MaxFourDigitYearMS
}

func calendarFields(date, clock map[string]string) LocalCalendarTime {
	return LocalCalendarTime{
		Year:        groupNumber(date, "year"),
		Month:       groupNumber(date, "month"),
		Day:         groupNumber(date, "day"),
		Hour:        groupNumber(clock, "hour"),
		Minute:      groupNumber(clock, "minute"),
		Second:      groupNumber(clock, "second"),
		Millisecond: fractionalMilliseconds(clock["fraction"]),
	}
}

func (t LocalCalendarTime) clockOutOfRange() bool {
	return t.Year == 0 || t.Hour > 23 || t.Minute > 59 || t.Second > 59
}

func (t LocalCalendarTime) wall() int64 {
	return utcEpoch(int64(t.Year), int64(t.Month), int64(t.Day), int64(t.Hour), int64(t.Minute), int64(t.Second), int64(t.Millisecond))
}

// ParseLocalCalendar reads one local calendar selector strictly, without
// consulting a process zone. The date and time texts are matched separately,
// so a malformed spelling, a non-existent calendar date such as February 30,
// and an out-of-range clock field answer distinct reasons.
func ParseLocalCalendar(date, clock string) LocalCalendarResult {
	dateGroups := groups(localDatePattern, date)
	timeGroups := groups(localTimePattern, clock)
	if dateGroups == nil || timeGroups == nil {
		return calendarRejected(LocalCalendarMalformed)
	}
	parts := calendarFields(dateGroups, timeGroups)
	if parts.clockOutOfRange() {
		return calendarRejected(LocalCalendarOutOfRange)
	}
	if !validDate(int64(parts.Year), int64(parts.Month), int64(parts.Day)) {
		return calendarRejected(LocalCalendarNotACalendarDate)
	}
	return LocalCalendarResult{Kind: KindAccepted, Time: &parts}
}

// ParseOffsetInstant parses one RFC 3339 instant whose numeric offset is part
// of the input. A bare `Z` and an explicit numeric offset are both accepted,
// and the offset is subtracted from the local wall-clock value. A negative zero
// offset, an offset whose hour or minute is out of range, and a non-existent
// calendar date are refused.
func ParseOffsetInstant(value string) InstantResult {
	g := groups(offsetInstant, value)
	if g == nil {
		return instantRejected(InstantNotRFC3339)
	}
	parts := calendarFields(g, g)
	if parts.clockOutOfRange() {
		return instantRejected(InstantOutOfRange)
	}
	if !validDate(int64(parts.Year), int64(parts.Month), int64(parts.Day)) {
		return instantRejected(InstantNotACalendarDate)
	}
	localEpoch := parts.wall()
	if g["zone"] == "Z" {
		return InstantResult{Kind: KindAccepted, Epoch: localEpoch}
	}
	offsetHour := groupNumber(g, "offsetHour")
	offsetMinute := groupNumber(g, "offsetMinute")
	if offsetHour > 23 || offsetMinute > 59 || (g["sign"] == "-" && offsetHour == 0 && offsetMinute == 0) {
		return instantRejected(InstantInvalidNumericOffset)
	}
	direction := int64(-1)
	if g["sign"] == "+" {
		direction = 1
	}
	return InstantResult{Kind: KindAccepted, Epoch: localEpoch - direction*int64(offsetHour*60+offsetMinute)*msPerMinute}
}

// FourDigitYearEpoch validates one canonical four-digit-year RFC 3339 UTC
// instant: exactly three fractional digits and a `Z`, years 0001 through 9999.
func FourDigitYearEpoch(value string) InstantResult {
	if strings.HasPrefix(value, "0000") || !utcInstant.MatchString(value) {
		return instantRejected(InstantNotRFC3339)
	}
	y, _ := strconv.ParseInt(value[0:4], 10, 64)
	mo, _ := strconv.ParseInt(value[5:7], 10, 64)
	d, _ := strconv.ParseInt(value[8:10], 10, 64)
	if !validDate(y, mo, d) {
		return instantRejected(InstantNotACalendarDate)
	}
	h, _ := strconv.ParseInt(value[11:13], 10, 64)
	mi, _ := strconv.ParseInt(value[14:16], 10, 64)
	s, _ := strconv.ParseInt(value[17:19], 10, 64)
	ms, _ := strconv.ParseInt(value[20:23], 10, 64)
	epoch := utcEpoch(y, mo, d, h, mi, s, ms)
	if !inFourDigitYearRange(epoch) || isoString(epoch) != value {
		return instantRejected(InstantNotACalendarDate)
	}
	return InstantResult{Kind: KindAccepted, Epoch: epoch}
}

// IsFourDigitYearInstant reports whether an epoch is representable as a
// canonical four-digit-year RFC 3339 UTC instant.
func IsFourDigitYearInstant(epoch int64) bool {
	return inFourDigitYearRange(epoch)
}

// FormatFourDigitYearInstant formats one epoch as the canonical four-digit-year
// RFC 3339 UTC instant; the boolean is false when the epoch is unrepresentable.
func FormatFourDigitYearInstant(epoch int64) (string, bool) {
	if !inFourDigitYearRange(epoch) {
		return "", false
	}
	return isoString(epoch), true
}

// CanonicalizeTimeZone validates and canonicalizes one raw IANA zone selector.
// A zone identity is stored on durable records and resolved again by another
// process, so an alias is answered by its ICU-canonical name. Abbreviations,
// numeric offsets, single-segment names, and unknown names are refused.
func CanonicalizeTimeZone(value string) TimeZoneResult {
	if value == "" {
		return zoneRejected(TimeZoneBlank)
	}
	if jsTrim(value) != value {
		return zoneRejected(TimeZonePadded)
	}
	if value != "UTC" && !ianaTimeZone.MatchString(value) {
		return zoneRejected(TimeZoneNotAreaLocation)
	}
	canonical, known := icuTimeZones[strings.ToLower(value)]
	if !known {
		return TimeZoneResult{Kind: KindRejected, Reason: TimeZoneUnsupported,
			Cause: &RangeError{Message: "Invalid time zone specified: " + value}}
	}
	if _, err := loadLocation(canonical); err != nil {
		return TimeZoneResult{Kind: KindRejected, Reason: TimeZoneUnsupported, Cause: err}
	}
	if canonical != "UTC" && !ianaTimeZone.MatchString(canonical) {
		return zoneRejected(TimeZoneNotCanonicalShape)
	}
	return TimeZoneResult{Kind: KindAccepted, TimeZone: canonical}
}

// ResolveLocalInstant resolves one local wall-clock value in an explicit zone.
// A value inside a forward transition's gap does not exist, so the boolean is
// false; a value inside an overlap resolves to the earlier instant. It answers
// a *RangeError when timeZone is not a known zone or the calendar value does
// not exist.
func ResolveLocalInstant(t LocalCalendarTime, timeZone string) (int64, bool, error) {
	if !validDate(int64(t.Year), int64(t.Month), int64(t.Day)) || t.Hour < 0 || t.Hour > 23 ||
		t.Minute < 0 || t.Minute > 59 || t.Second < 0 || t.Second > 59 || t.Millisecond < 0 || t.Millisecond > 999 {
		return 0, false, &RangeError{Message: "value out of range"}
	}
	loc, err := loadLocation(timeZone)
	if err != nil {
		return 0, false, err
	}
	epoch, ok := resolveWall(loc, t.wall())
	return epoch, ok, nil
}
