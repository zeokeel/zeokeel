// Port of DSH packages/schedule/schedule/src/domain.ts.
//
// Host task decoding, timing validation, occurrence selection, and reminder
// framing. Every calendar operation goes through packages/util/time, the Go
// port of @deepseek-ai/dsh-util-time, which owns the bounded Cron/RRULE
// engines and the IANA zone vocabulary DSH used Temporal/Intl for.

package schedule

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	stdtime "time"

	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
)

// MinEveryIntervalSeconds is the minimum supported fixed-rate interval.
const MinEveryIntervalSeconds = 60

// MAX_TITLE_LENGTH is the maximum stored task title length.
const MaxTitleLength = 120

// clockTimePattern is the strict local clock time of the wall-clock selectors.
var clockTimePattern = regexp.MustCompile(`^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,3})?$`)

const maxSafeInteger = 1<<53 - 1

// ScheduleLogError is a failure from malformed or transition-invalid durable
// Schedule data (DSH `ScheduleLogError`).
type ScheduleLogError struct {
	// Message is the package-specific violated invariant.
	Message string
}

// Error implements error.
func (e *ScheduleLogError) Error() string { return e.Message }

// ErrorName is the JavaScript `name`.
func (e *ScheduleLogError) ErrorName() string { return "ScheduleLogError" }

// ErrorCode is the stable machine-readable code.
func (e *ScheduleLogError) ErrorCode() string { return "corrupt_schedule_log" }

func logErrorf(format string, args ...any) *ScheduleLogError {
	return &ScheduleLogError{Message: fmt.Sprintf(format, args...)}
}

// ScheduleInputError is a failure from a model-supplied Schedule rule or
// target Session that cannot become a record (DSH `ScheduleInputError`).
type ScheduleInputError struct {
	// Code is the stable public Schedule input discriminator.
	Code string
	// Message is the stable public diagnostic.
	Message string
	// Cause is the optional contained implementation cause.
	Cause error
}

// Error implements error.
func (e *ScheduleInputError) Error() string { return e.Message }

// ErrorName is the JavaScript `name`.
func (e *ScheduleInputError) ErrorName() string { return "ScheduleInputError" }

// ErrorCode is the stable public Schedule input discriminator.
func (e *ScheduleInputError) ErrorCode() string { return e.Code }

// Unwrap exposes the contained implementation cause.
func (e *ScheduleInputError) Unwrap() error { return e.Cause }

// Public Schedule input codes.
const (
	CodeInvalidPrompt    = "invalid_prompt"
	CodeInvalidSelector  = "invalid_selector"
	CodeInvalidRule      = "invalid_rule"
	CodeInvalidTimeZone  = "invalid_time_zone"
	CodeNotFuture        = "not_future"
	CodeTimeOutOfRange   = "time_out_of_range"
	CodeFrequencyTooHigh = "frequency_too_high"
	CodeSubagentSession  = "subagent_session"
	CodeInternalSchedule = "internal_error"
)

func inputErrorf(code, format string, args ...any) *ScheduleInputError {
	return &ScheduleInputError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func inputError(code, message string) *ScheduleInputError {
	return &ScheduleInputError{Code: code, Message: message}
}

func inputErrorCause(code, message string, cause error) *ScheduleInputError {
	return &ScheduleInputError{Code: code, Message: message, Cause: cause}
}

// RecurringOccurrence is one latest-only recurring decision derived without
// enumerating a backlog.
type RecurringOccurrence struct {
	// OccurrenceAt is the latest occurrence due at the decision time.
	OccurrenceAt string
	// NextScheduledAt is the first eligible target after the decision; empty
	// is exhaustion (DSH omits the field).
	NextScheduledAt string
}

// ScheduleIDValue brands a raw task id without changing its runtime value
// (DSH `ScheduleId(value)`); Go has no brand, so it is the identity.
func ScheduleIDValue(value string) ScheduleID { return value }

// IsRecord narrows an unknown value to a non-array object.
func IsRecord(value any) bool {
	if value == nil {
		return false
	}
	switch value.(type) {
	case map[string]any, map[string]json.RawMessage:
		return true
	}
	return false
}

// HasExactKeys reports whether every expected key is present in value and no
// other key is present.
func HasExactKeys(value map[string]json.RawMessage, expected []string) bool {
	allowed := make(map[string]bool, len(expected))
	for _, key := range expected {
		allowed[key] = true
		if _, ok := value[key]; !ok {
			return false
		}
	}
	for key := range value {
		if !allowed[key] {
			return false
		}
	}
	return true
}

// HasExactObjectKeys is HasExactKeys over a decoded JSON object.
func HasExactObjectKeys(value map[string]any, expected []string) bool {
	allowed := make(map[string]bool, len(expected))
	for _, key := range expected {
		allowed[key] = true
		if _, ok := value[key]; !ok {
			return false
		}
	}
	for key := range value {
		if !allowed[key] {
			return false
		}
	}
	return true
}

// RequiredTitleMessage is the stable diagnostic for a title that is missing
// or empty after trimming.
const RequiredTitleMessage = "title is required and must be non-empty after trimming."

// ScheduleTitle validates the title supplied at creation.
func ScheduleTitle(title string) (string, error) {
	if jsTrim(title) == "" {
		return "", inputError(CodeInvalidPrompt, RequiredTitleMessage)
	}
	normalized := jsTrim(title)
	if len([]rune(normalized)) > MaxTitleLength {
		return "", inputErrorf(CodeInvalidPrompt, "title must be at most %d characters.", MaxTitleLength)
	}
	return normalized, nil
}

// DecodeStoredTitle validates one required stored title at the durable
// boundary.
func DecodeStoredTitle(value any) (string, error) {
	title, ok := value.(string)
	if !ok || jsTrim(title) == "" {
		return "", &ScheduleLogError{Message: RequiredTitleMessage}
	}
	if len([]rune(title)) > MaxTitleLength {
		return "", logErrorf("title must be at most %d characters", MaxTitleLength)
	}
	if jsTrim(title) != title {
		return "", logErrorf("title must be a trimmed string")
	}
	return title, nil
}

// decodeRecordTitle decodes the required stored title of one durable Host
// record, then requires its exact key set.
func decodeRecordTitle(value map[string]json.RawMessage, expected []string, message string) (string, error) {
	var raw any
	if field, ok := value["title"]; ok {
		if err := json.Unmarshal(field, &raw); err != nil {
			return "", &ScheduleLogError{Message: RequiredTitleMessage}
		}
	}
	title, err := DecodeStoredTitle(raw)
	if err != nil {
		return "", err
	}
	if !HasExactKeys(value, expected) {
		return "", &ScheduleLogError{Message: message}
	}
	return title, nil
}

// DecodeID validates one stable task id at the durable boundary.
func DecodeID(value any) (ScheduleID, error) {
	id, ok := value.(string)
	if !ok || id == "" || jsTrim(id) != id {
		return "", logErrorf("schedule id must be a non-empty string without surrounding whitespace")
	}
	return id, nil
}

const nonCanonicalInstantMessage = "scheduledAt must be a canonical four-digit-year RFC 3339 UTC instant"

// DecodeInstant validates one canonical four-digit-year UTC instant at the
// durable boundary.
func DecodeInstant(value any) (string, error) {
	instant, ok := value.(string)
	if !ok {
		return "", &ScheduleLogError{Message: nonCanonicalInstantMessage}
	}
	parsed := timeutil.FourDigitYearEpoch(instant)
	if parsed.Kind != timeutil.KindAccepted {
		return "", &ScheduleLogError{Message: instantDiagnostic(parsed.Reason)}
	}
	return instant, nil
}

// instantDiagnostic maps one shared instant rejection onto the stable
// stored-data diagnostic.
func instantDiagnostic(reason timeutil.InstantRejection) string {
	switch reason {
	case timeutil.InstantNotACalendarDate:
		return "scheduledAt is not a real UTC calendar instant"
	default:
		return nonCanonicalInstantMessage
	}
}

// timeZoneError maps one shared zone rejection onto the stable Schedule input
// code.
func timeZoneError(reason timeutil.TimeZoneRejection, cause error) *ScheduleInputError {
	switch reason {
	case timeutil.TimeZoneNotCanonicalShape:
		return inputErrorCause(CodeInvalidTimeZone,
			"time_zone must resolve to UTC or an IANA Area/Location name.", cause)
	default:
		return inputErrorCause(CodeInvalidTimeZone,
			"time_zone must be UTC or a valid IANA Area/Location name.", cause)
	}
}

// CanonicalizeTimeZone validates and canonicalizes one raw IANA time-zone
// selector.
func CanonicalizeTimeZone(value string) (string, error) {
	resolved := timeutil.CanonicalizeTimeZone(value)
	if resolved.Kind != timeutil.KindAccepted {
		return "", timeZoneError(resolved.Reason, resolved.Cause)
	}
	return resolved.TimeZone, nil
}

// ParseLocalAt parses strict local calendar fields without consulting a
// process time zone.
func ParseLocalAt(value LocalAtInput) (timeutil.LocalCalendarTime, error) {
	parsed := timeutil.ParseLocalCalendar(value.Date, value.Time)
	if parsed.Kind != timeutil.KindAccepted {
		return timeutil.LocalCalendarTime{}, inputError(CodeInvalidRule, localCalendarDiagnostic(parsed.Reason))
	}
	return *parsed.Time, nil
}

// localCalendarDiagnostic maps one shared local-calendar rejection onto the
// stable Schedule diagnostic.
func localCalendarDiagnostic(reason timeutil.LocalCalendarRejection) string {
	switch reason {
	case timeutil.LocalCalendarMalformed:
		return "Local at requires date YYYY-MM-DD and time HH:mm:ss with optional one-to-three digit milliseconds."
	case timeutil.LocalCalendarNotACalendarDate:
		return "The at value must be a real ISO calendar date and time."
	default:
		return "The local at value must be a real ISO calendar date and time."
	}
}

// resolveLocalAt resolves a local one-shot, rejecting nonexistent wall-clock
// times.
func resolveLocalAt(parts timeutil.LocalCalendarTime, timeZone string) (int64, error) {
	target, ok, err := timeutil.ResolveLocalInstant(parts, timeZone)
	if err != nil {
		return 0, inputErrorCause(CodeInvalidRule, "The local at value must be a real ISO calendar date and time.", err)
	}
	if !ok {
		return 0, inputError(CodeInvalidRule, "The local at time does not exist in the selected time zone.")
	}
	return target, nil
}

// FutureInstant requires a safe, representable, strictly future UTC target.
func FutureInstant(epoch int64, now int64) (string, error) {
	instant, ok := timeutil.FormatFourDigitYearInstant(epoch)
	if !ok || !isSafeInteger(float64(now)) {
		return "", inputError(CodeTimeOutOfRange,
			"The scheduled time must be representable as a four-digit-year RFC 3339 UTC instant.")
	}
	if epoch <= now {
		return "", inputError(CodeNotFuture, "The scheduled time must be strictly in the future.")
	}
	return instant, nil
}

// parseAtOffsetInstant parses a strict RFC 3339 instant whose numeric offset
// is part of the input.
func parseAtOffsetInstant(value string) (int64, error) {
	parsed := timeutil.ParseOffsetInstant(value)
	if parsed.Kind == timeutil.KindAccepted {
		return parsed.Epoch, nil
	}
	switch parsed.Reason {
	case timeutil.InstantNotRFC3339:
		return 0, inputError(CodeInvalidRule,
			"at must use YYYY-MM-DDTHH:mm:ss with optional 1-3 digit fractional seconds and an explicit Z or numeric offset.")
	case timeutil.InstantInvalidNumericOffset:
		return 0, inputError(CodeInvalidRule, "The at numeric offset is invalid.")
	default:
		return 0, inputError(CodeInvalidRule, "The at value must be a real ISO calendar date and time.")
	}
}

// decodePrompt validates one stored prompt field.
func decodePrompt(kind string, value any) (string, error) {
	prompt, ok := value.(string)
	if !ok || prompt == "" || jsTrim(prompt) != prompt {
		return "", logErrorf("%s prompt must be non-empty and already trimmed", kind)
	}
	return prompt, nil
}

// decodeAfterRecord decodes a delayed one-shot Host record.
func decodeAfterRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "afterSeconds", "scheduledAt"},
		"after schedule must contain exactly id, kind, title, prompt, afterSeconds, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, secondsValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "afterSeconds": &secondsValue, "id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("after", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	seconds, ok := numberValue(secondsValue)
	if !ok || !isSafeInteger(seconds) || seconds <= 0 {
		return ScheduleRecord{}, logErrorf("afterSeconds must be a positive safe integer")
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindAfter, Title: title, Prompt: prompt,
		AfterSeconds: &seconds, ScheduledAt: instant,
	}, nil
}

// decodeAtRecord decodes an absolute one-shot Host record.
func decodeAtRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "scheduledAt"},
		"at schedule must contain exactly id, kind, title, prompt, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("at", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{ID: string(id), Kind: KindAt, Title: title, Prompt: prompt, ScheduledAt: instant}, nil
}

// decodeEveryRecord decodes a fixed-rate Host record.
func decodeEveryRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "everySeconds", "scheduledAt"},
		"every schedule must contain exactly id, kind, title, prompt, everySeconds, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, secondsValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "everySeconds": &secondsValue, "id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("every", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	seconds, numeric := numberValue(secondsValue)
	interval := math.NaN()
	if numeric {
		interval = seconds * 1000
	}
	if !numeric || !isSafeInteger(seconds) || seconds < MinEveryIntervalSeconds || !isSafeInteger(interval) {
		return ScheduleRecord{}, logErrorf("everySeconds must be a safe integer of at least %d", MinEveryIntervalSeconds)
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindEvery, Title: title, Prompt: prompt,
		EverySeconds: &seconds, ScheduledAt: instant,
	}, nil
}

// LocalClockTime parses one strict local clock time shared by the wall-clock
// selectors and returns it normalized to HH:mm:ss.SSS.
func LocalClockTime(value, selector string) (string, error) {
	if !clockTimePattern.MatchString(value) {
		return "", inputErrorf(CodeInvalidRule,
			"%s.time must use HH:mm:ss with optional 1-3 fractional digits, without leap seconds or 24:00.", selector)
	}
	return normalizeClockTime(value), nil
}

// normalizeClockTime pads the fractional part to exactly three digits.
func normalizeClockTime(value string) string {
	if dot := strings.IndexByte(value, '.'); dot >= 0 {
		fraction := value[dot+1:]
		return value[:dot+1] + fraction + strings.Repeat("0", 3-len(fraction))
	}
	return value + ".000"
}

// dailyTime parses the daily selector's local clock time.
func dailyTime(value string) (string, error) { return LocalClockTime(value, "daily") }

// WeeklyTime parses one strict local clock time accepted by the weekly
// selector.
func WeeklyTime(value string) (string, error) { return LocalClockTime(value, "weekly") }

// rethrowLogError fails already-typed durable values without wrapping the
// stored-data diagnostic.
func rethrowLogError(err error) error {
	return &ScheduleLogError{Message: fmt.Sprintf("%v", err)}
}

// decodeDailyRecord decodes a Host daily rule without re-resolving its
// committed UTC target.
func decodeDailyRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "time", "timeZone", "scheduledAt"},
		"daily schedule must contain exactly id, kind, title, prompt, time, timeZone, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, timeValue, zoneValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "time": &timeValue, "timeZone": &zoneValue,
		"id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("daily", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	clock, clockOk := timeValue.(string)
	zone, zoneOk := zoneValue.(string)
	if !clockOk || !zoneOk {
		return ScheduleRecord{}, logErrorf("daily time and timeZone must be strings")
	}
	normalized, err := dailyTime(clock)
	if err == nil {
		_, err = CanonicalizeTimeZone(zone)
	}
	if err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	if clock != normalized {
		return ScheduleRecord{}, logErrorf("daily time must be normalized to HH:mm:ss.SSS")
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindDaily, Title: title, Prompt: prompt,
		Time: clock, TimeZone: zone, ScheduledAt: instant,
	}, nil
}

// NormalizeWeekdays normalizes the explicit ISO weekday set of one weekly
// rule.
func NormalizeWeekdays(weekdays any) ([]float64, error) {
	list, ok := weekdays.([]any)
	if !ok || len(list) == 0 {
		return nil, inputError(CodeInvalidRule, "weekly.weekdays must be a non-empty array of ISO weekday numbers.")
	}
	unique := map[float64]bool{}
	for _, entry := range list {
		weekday, numeric := numberValue(entry)
		if !numeric || !isSafeInteger(weekday) || weekday < 1 || weekday > 7 {
			return nil, inputError(CodeInvalidRule,
				"Each weekly.weekdays entry must be an integer from 1 (Monday) through 7 (Sunday).")
		}
		if unique[weekday] {
			return nil, inputErrorf(CodeInvalidRule, "weekly.weekdays must not repeat weekday %s.", jsNumber(weekday))
		}
		unique[weekday] = true
	}
	ordered := make([]float64, 0, len(unique))
	for weekday := range unique {
		ordered = append(ordered, weekday)
	}
	sort.Float64s(ordered)
	return ordered, nil
}

// decodeWeeklyRecord decodes a Host weekly rule without re-resolving its
// committed UTC target.
func decodeWeeklyRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "time", "timeZone", "weekdays", "scheduledAt"},
		"weekly schedule must contain exactly id, kind, title, prompt, time, timeZone, weekdays, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, timeValue, zoneValue, weekdaysValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "time": &timeValue, "timeZone": &zoneValue,
		"weekdays": &weekdaysValue, "id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("weekly", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	clock, clockOk := timeValue.(string)
	zone, zoneOk := zoneValue.(string)
	if !clockOk || !zoneOk {
		return ScheduleRecord{}, logErrorf("weekly time and timeZone must be strings")
	}
	if _, err := CanonicalizeTimeZone(zone); err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	normalized, err := WeeklyTime(clock)
	if err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	if clock != normalized {
		return ScheduleRecord{}, logErrorf("weekly time must be normalized to HH:mm:ss.SSS")
	}
	storedList, isList := weekdaysValue.([]any)
	weekdays, err := NormalizeWeekdays(weekdaysValue)
	if err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	if !isList || len(weekdays) != len(storedList) {
		return ScheduleRecord{}, logErrorf("weekly weekdays must be normalized to unique ascending ISO weekday numbers")
	}
	for index, weekday := range weekdays {
		stored, numeric := numberValue(storedList[index])
		if !numeric || stored != weekday {
			return ScheduleRecord{}, logErrorf("weekly weekdays must be normalized to unique ascending ISO weekday numbers")
		}
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindWeekly, Title: title, Prompt: prompt,
		Time: clock, TimeZone: zone, Weekdays: weekdays, ScheduledAt: instant,
	}, nil
}

// decodeCronRecord decodes a Host cron rule without re-resolving its
// committed UTC target.
func decodeCronRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	title, err := decodeRecordTitle(value,
		[]string{"id", "kind", "title", "prompt", "expression", "timeZone", "scheduledAt"},
		"cron schedule must contain exactly id, kind, title, prompt, expression, timeZone, and scheduledAt")
	if err != nil {
		return ScheduleRecord{}, err
	}
	var promptValue, expressionValue, zoneValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"prompt": &promptValue, "expression": &expressionValue, "timeZone": &zoneValue,
		"id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	prompt, err := decodePrompt("cron", promptValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	expression, expressionOk := expressionValue.(string)
	zone, zoneOk := zoneValue.(string)
	if !expressionOk || !zoneOk {
		return ScheduleRecord{}, logErrorf("cron expression and timeZone must be strings")
	}
	if _, err := CanonicalizeTimeZone(zone); err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	canonical, err := CanonicalizeCronExpression(expression)
	if err != nil {
		return ScheduleRecord{}, rethrowLogError(err)
	}
	if expression != canonical {
		return ScheduleRecord{}, logErrorf("cron expression must be canonical")
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindCron, Title: title, Prompt: prompt,
		Expression: expression, TimeZone: zone, ScheduledAt: instant,
	}, nil
}

// DecodeScheduleRecord decodes one of the seven current Host timing records
// without recomputing its committed occurrence.
func DecodeScheduleRecord(value any) (ScheduleRecord, error) {
	fields, ok := recordFields(value)
	if !ok {
		return ScheduleRecord{}, logErrorf("schedule record must be an object")
	}
	var kind any
	if raw, ok := fields["kind"]; ok {
		if err := json.Unmarshal(raw, &kind); err != nil {
			return ScheduleRecord{}, logErrorf("schedule kind must be \"after\", \"at\", \"every\", \"daily\", \"weekly\", \"cron\", or \"rrule\"")
		}
	}
	switch kind {
	case KindAfter:
		return decodeAfterRecord(fields)
	case KindAt:
		return decodeAtRecord(fields)
	case KindEvery:
		return decodeEveryRecord(fields)
	case KindDaily:
		return decodeDailyRecord(fields)
	case KindWeekly:
		return decodeWeeklyRecord(fields)
	case KindCron:
		return decodeCronRecord(fields)
	case KindRRule:
		return decodeRRuleScheduleRecord(fields)
	default:
		return ScheduleRecord{}, logErrorf("schedule kind must be \"after\", \"at\", \"every\", \"daily\", \"weekly\", \"cron\", or \"rrule\"")
	}
}

// recordFields projects an untrusted durable record onto its raw members.
func recordFields(value any) (map[string]json.RawMessage, bool) {
	switch typed := value.(type) {
	case map[string]json.RawMessage:
		return typed, true
	case json.RawMessage:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(typed, &fields); err != nil || fields == nil {
			return nil, false
		}
		return fields, true
	case map[string]any:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return nil, false
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &fields); err != nil {
			return nil, false
		}
		return fields, true
	}
	return nil, false
}

// ResolveEveryOccurrence resolves one fixed-rate decision without enumerating
// missed occurrences.
func ResolveEveryOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	if record.EverySeconds == nil {
		return RecurringOccurrence{}, logErrorf("every record lacks everySeconds")
	}
	target, ok := parseInstantMillis(record.ScheduledAt)
	interval := *record.EverySeconds * 1000
	if !timeutil.IsFourDigitYearInstant(acceptedAt) {
		return RecurringOccurrence{}, logErrorf("every acceptedAt must be a representable four-digit-year instant")
	}
	if !ok || !isSafeInteger(interval) || interval <= 0 {
		return RecurringOccurrence{}, logErrorf("every interval milliseconds must be a positive safe integer")
	}
	if acceptedAt < target {
		return RecurringOccurrence{}, logErrorf("every dispatch cannot precede the active scheduledAt")
	}
	steps := math.Floor((float64(acceptedAt) - float64(target)) / interval)
	occurrence := float64(target) + steps*interval
	if !isSafeInteger(occurrence) || occurrence < float64(target) || occurrence > float64(acceptedAt) {
		return RecurringOccurrence{}, logErrorf("every occurrence arithmetic must stay within the accepted interval")
	}
	occurrenceAt := canonicalInstant(int64(occurrence))
	next := int64(occurrence + interval)
	if !timeutil.IsFourDigitYearInstant(next) {
		return RecurringOccurrence{OccurrenceAt: occurrenceAt}, nil
	}
	return RecurringOccurrence{OccurrenceAt: occurrenceAt, NextScheduledAt: canonicalInstant(next)}, nil
}

// localDate projects an explicit instant onto a calendar date in a zone.
func localDate(epoch int64, timeZone string) stdtime.Time {
	loc, err := loadZone(timeZone)
	if err != nil {
		loc = stdtime.UTC
	}
	year, month, day := stdtime.UnixMilli(epoch).In(loc).Date()
	return dateOf(year, month, day)
}

// dateOf builds a zone-free calendar date at UTC midnight.
func dateOf(year int, month stdtime.Month, day int) stdtime.Time {
	return stdtime.Date(year, month, day, 0, 0, 0, 0, stdtime.UTC)
}

// weekdayMatch reports whether a local calendar date is selected.
type weekdayMatch func(date stdtime.Time) bool

// everyDate skips no local date; used by a rule that selects by time alone.
func everyDate(stdtime.Time) bool { return true }

// weekdaySet selects the explicit ISO weekdays of one normalized weekly rule.
func weekdaySet(weekdays []float64) weekdayMatch {
	selected := map[int]bool{}
	for _, weekday := range weekdays {
		selected[int(weekday)] = true
	}
	return func(date stdtime.Time) bool {
		// ISO weekday: Monday 1 through Sunday 7.
		return selected[int(date.Weekday()+6)%7+1]
	}
}

// calendarTimeOf builds the wall-clock value of one date and normalized
// clock time.
func calendarTimeOf(date stdtime.Time, clock string) timeutil.LocalCalendarTime {
	hour, _ := strconv.Atoi(clock[0:2])
	minute, _ := strconv.Atoi(clock[3:5])
	second, _ := strconv.Atoi(clock[6:8])
	millisecond := 0
	if len(clock) > 9 {
		millisecond, _ = strconv.Atoi(clock[9:12])
	}
	return timeutil.LocalCalendarTime{
		Year: date.Year(), Month: int(date.Month()), Day: date.Day(),
		Hour: hour, Minute: minute, Second: second, Millisecond: millisecond,
	}
}

// nextMatchingTarget finds the first actual occurrence after now and, when
// supplied, after a delivered date.
func nextMatchingTarget(clock, timeZone string, now int64, matches weekdayMatch, afterDate *stdtime.Time) (string, error) {
	date := localDate(now, timeZone)
	lastDate := localDate(timeutil.MaxFourDigitYearMS, "UTC").AddDate(0, 0, 1)
	if afterDate != nil && !date.After(*afterDate) {
		date = afterDate.AddDate(0, 0, 1)
	}
	for ; !date.After(lastDate); date = date.AddDate(0, 0, 1) {
		if !matches(date) {
			continue
		}
		target, ok, err := timeutil.ResolveLocalInstant(calendarTimeOf(date, clock), timeZone)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		if target > timeutil.MaxFourDigitYearMS {
			return "", nil
		}
		if target >= timeutil.MinFourDigitYearMS && target > now {
			return canonicalInstant(target), nil
		}
	}
	return "", nil
}

// latestDueOccurrence finds the latest actual occurrence at or before a
// decision without leaving the committed floor.
func latestDueOccurrence(timeZone string, matches weekdayMatch, clock string, acceptedAt, savedTarget int64) (int64, error) {
	// Offsets are less than 24 hours; a date-line rollback can make the
	// current local date earlier than a due date.
	date := localDate(acceptedAt, "UTC").AddDate(0, 0, 1)
	for {
		if matches(date) {
			candidate, ok, err := timeutil.ResolveLocalInstant(calendarTimeOf(date, clock), timeZone)
			if err != nil {
				return 0, err
			}
			if ok && candidate <= acceptedAt {
				// A committed target remains due even if current tzdata places
				// the rule before it.
				return max(candidate, savedTarget), nil
			}
		}
		date = date.AddDate(0, 0, -1)
	}
}

// AcceptedDecision resolves a wall-clock rule only when its decision is at a
// representable four-digit-year instant.
func AcceptedDecision(selector string, acceptedAt int64) (int64, error) {
	if !timeutil.IsFourDigitYearInstant(acceptedAt) {
		return 0, logErrorf("%s acceptedAt must be a representable four-digit-year instant", selector)
	}
	return acceptedAt, nil
}

// nextDailyTarget finds the first actual daily occurrence after now and,
// when supplied, after a delivered date.
func nextDailyTarget(clock, timeZone string, now int64, afterDate *stdtime.Time) (string, error) {
	return nextMatchingTarget(clock, timeZone, now, everyDate, afterDate)
}

// ResolveDailyOccurrence resolves a daily decision near the decision's local
// date, not across its missed history.
func ResolveDailyOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	decision, err := AcceptedDecision("daily", acceptedAt)
	if err != nil {
		return RecurringOccurrence{}, err
	}
	savedTarget, ok := parseInstantMillis(record.ScheduledAt)
	if !ok {
		return RecurringOccurrence{}, logErrorf("daily scheduledAt must be a representable instant")
	}
	if decision < savedTarget {
		return RecurringOccurrence{}, logErrorf("daily dispatch cannot precede the active scheduledAt")
	}
	clock, err := dailyTime(record.Time)
	if err != nil {
		return RecurringOccurrence{}, logErrorf("%v", err)
	}
	occurrence, err := latestDueOccurrence(record.TimeZone, everyDate, clock, decision, savedTarget)
	if err != nil {
		return RecurringOccurrence{}, err
	}
	occurrenceAt := canonicalInstant(occurrence)
	next, err := nextDailyTarget(clock, record.TimeZone, decision, timePtr(localDate(occurrence, record.TimeZone)))
	if err != nil {
		return RecurringOccurrence{}, err
	}
	return RecurringOccurrence{OccurrenceAt: occurrenceAt, NextScheduledAt: next}, nil
}

// nextWeeklyTarget finds the first actual weekly occurrence after now and,
// when supplied, after a delivered date.
func nextWeeklyTarget(clock, timeZone string, weekdays []float64, now int64, afterDate *stdtime.Time) (string, error) {
	return nextMatchingTarget(clock, timeZone, now, weekdaySet(weekdays), afterDate)
}

// ResolveWeeklyOccurrence resolves a weekly decision near the decision's
// local date, not across its missed history.
func ResolveWeeklyOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	decision, err := AcceptedDecision("weekly", acceptedAt)
	if err != nil {
		return RecurringOccurrence{}, err
	}
	savedTarget, ok := parseInstantMillis(record.ScheduledAt)
	if !ok {
		return RecurringOccurrence{}, logErrorf("weekly scheduledAt must be a representable instant")
	}
	if decision < savedTarget {
		return RecurringOccurrence{}, logErrorf("weekly dispatch cannot precede the active scheduledAt")
	}
	clock, err := WeeklyTime(record.Time)
	if err != nil {
		return RecurringOccurrence{}, logErrorf("%v", err)
	}
	weekdays, err := NormalizeWeekdays(numberList(record.Weekdays))
	if err != nil {
		return RecurringOccurrence{}, logErrorf("%v", err)
	}
	occurrence, err := latestDueOccurrence(record.TimeZone, weekdaySet(weekdays), clock, decision, savedTarget)
	if err != nil {
		return RecurringOccurrence{}, err
	}
	occurrenceAt := canonicalInstant(occurrence)
	next, err := nextWeeklyTarget(clock, record.TimeZone, weekdays, decision, timePtr(localDate(occurrence, record.TimeZone)))
	if err != nil {
		return RecurringOccurrence{}, err
	}
	return RecurringOccurrence{OccurrenceAt: occurrenceAt, NextScheduledAt: next}, nil
}

// ResolveCronOccurrence resolves a Cron rule through the shared bounded
// recurrence engine.
func ResolveCronOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	if _, err := AcceptedDecision("cron", acceptedAt); err != nil {
		return RecurringOccurrence{}, err
	}
	savedTarget, ok := parseInstantMillis(record.ScheduledAt)
	if !ok || acceptedAt < savedTarget {
		return RecurringOccurrence{}, logErrorf("cron dispatch cannot precede the active scheduledAt")
	}
	parsed, err := readRecurrence(timeutil.ParseCron(record.Expression, record.TimeZone), func(c *timeutil.Cron) *timeutil.Cron { return c })
	if err != nil {
		return RecurringOccurrence{}, err
	}
	occurrence, err := parsed.Resolve(record.ScheduledAt, acceptedAt)
	if err != nil {
		return RecurringOccurrence{}, logErrorf("%v", err)
	}
	return RecurringOccurrence{OccurrenceAt: occurrence.OccurrenceAt, NextScheduledAt: occurrence.NextScheduledAt}, nil
}

// ResolveRecurringOccurrence resolves one due recurring Host record with its
// rule-specific calendar or interval arithmetic.
func ResolveRecurringOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	switch record.Kind {
	case KindEvery:
		return ResolveEveryOccurrence(record, acceptedAt)
	case KindDaily:
		return ResolveDailyOccurrence(record, acceptedAt)
	case KindWeekly:
		return ResolveWeeklyOccurrence(record, acceptedAt)
	case KindCron:
		return ResolveCronOccurrence(record, acceptedAt)
	case KindRRule:
		return ResolveRRuleOccurrence(record, acceptedAt)
	}
	return RecurringOccurrence{}, logErrorf("schedule kind %q is not recurring", record.Kind)
}

// normalizePrompt trims a caller-supplied prompt and requires it non-empty.
func normalizePrompt(prompt string) (string, error) {
	normalized := jsTrim(prompt)
	if normalized == "" {
		return "", inputError(CodeInvalidPrompt, "prompt must be non-empty after trimming.")
	}
	return normalized, nil
}

// CreateAfterScheduleRecord validates a model after rule and computes its
// durable target.
func CreateAfterScheduleRecord(id ScheduleID, prompt string, afterSeconds float64, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if !isSafeInteger(afterSeconds) || afterSeconds <= 0 {
		return ScheduleRecord{}, inputError(CodeInvalidRule, "after_seconds must be a positive safe integer.")
	}
	delay := afterSeconds * 1000
	target := float64(now) + delay
	if !isSafeInteger(target) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"The scheduled time must be representable as a four-digit-year RFC 3339 UTC instant.")
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	scheduledAt, err := FutureInstant(int64(target), now)
	if err != nil {
		return ScheduleRecord{}, err
	}
	seconds := afterSeconds
	return ScheduleRecord{
		ID: string(id), Kind: KindAfter, Title: normalizedTitle, Prompt: normalizedPrompt,
		AfterSeconds: &seconds, ScheduledAt: scheduledAt,
	}, nil
}

// CreateAtScheduleRecord validates an absolute selector and computes its sole
// durable UTC target.
func CreateAtScheduleRecord(id ScheduleID, prompt string, at json.RawMessage, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	target, err := ParseAtInput(at)
	if err != nil {
		return ScheduleRecord{}, err
	}
	scheduledAt, err := FutureInstant(target, now)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{ID: string(id), Kind: KindAt, Title: normalizedTitle, Prompt: normalizedPrompt, ScheduledAt: scheduledAt}, nil
}

// ParseAtInput parses an absolute selector without requiring it to be future.
func ParseAtInput(at json.RawMessage) (int64, error) {
	if at == nil {
		return 0, inputError(CodeInvalidRule, "at must be an explicit-offset string or local calendar object.")
	}
	var asString string
	if err := json.Unmarshal(at, &asString); err == nil {
		return parseAtOffsetInstant(asString)
	}
	var object map[string]any
	if err := json.Unmarshal(at, &object); err != nil || object == nil {
		return 0, inputError(CodeInvalidRule, "at must be an explicit-offset string or local calendar object.")
	}
	if !HasExactObjectKeys(object, []string{"date", "time", "time_zone"}) {
		return 0, inputError(CodeInvalidRule, "Local at must contain exactly date, time, and time_zone.")
	}
	date, dateOk := object["date"].(string)
	clock, clockOk := object["time"].(string)
	if !dateOk || !clockOk {
		return 0, inputError(CodeInvalidRule, "Local at date and time must be strings.")
	}
	rawTimeZone, zoneOk := object["time_zone"].(string)
	if !zoneOk {
		return 0, inputError(CodeInvalidTimeZone, "time_zone must be a string.")
	}
	canonicalZone, err := CanonicalizeTimeZone(rawTimeZone)
	if err != nil {
		return 0, err
	}
	parts, err := ParseLocalAt(LocalAtInput{Date: date, Time: clock, TimeZone: rawTimeZone})
	if err != nil {
		return 0, err
	}
	return resolveLocalAt(parts, canonicalZone)
}

// CreateEveryScheduleRecord validates a fixed-rate selector and computes the
// first target of a new interval anchor.
func CreateEveryScheduleRecord(id ScheduleID, prompt string, everySeconds float64, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if !isSafeInteger(everySeconds) {
		return ScheduleRecord{}, inputError(CodeInvalidRule, "every_seconds must be a safe integer.")
	}
	if everySeconds < MinEveryIntervalSeconds {
		return ScheduleRecord{}, inputErrorf(CodeFrequencyTooHigh,
			"every_seconds must be at least %d.", MinEveryIntervalSeconds)
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	interval := everySeconds * 1000
	target := float64(now) + interval
	if !isSafeInteger(target) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"The scheduled time must be representable as a four-digit-year RFC 3339 UTC instant.")
	}
	scheduledAt, err := FutureInstant(int64(target), now)
	if err != nil {
		return ScheduleRecord{}, err
	}
	seconds := everySeconds
	return ScheduleRecord{
		ID: string(id), Kind: KindEvery, Title: normalizedTitle, Prompt: normalizedPrompt,
		EverySeconds: &seconds, ScheduledAt: scheduledAt,
	}, nil
}

// CreateDailyScheduleRecord creates a daily wall-clock rule with a strictly
// future committed UTC target.
func CreateDailyScheduleRecord(id ScheduleID, prompt string, daily DailyInput, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	parsed, err := ParseDailyInput(daily)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if !timeutil.IsFourDigitYearInstant(now) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"Daily creation time must be a representable four-digit-year UTC instant.")
	}
	scheduledAt, err := nextDailyTarget(parsed.Time, parsed.TimeZone, now, nil)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if scheduledAt == "" {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"No future daily occurrence is representable as a four-digit-year UTC instant.")
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindDaily, Title: normalizedTitle, Prompt: normalizedPrompt,
		Time: parsed.Time, TimeZone: parsed.TimeZone, ScheduledAt: scheduledAt,
	}, nil
}

// DailySelector is the normalized daily selector.
type DailySelector struct {
	// Time is the normalized HH:mm:ss.SSS local time.
	Time string
	// TimeZone is the canonical zone.
	TimeZone string
}

// ParseDailyInput normalizes a daily selector without calculating a new
// committed target.
func ParseDailyInput(daily DailyInput) (DailySelector, error) {
	if daily.Time == "" {
		return DailySelector{}, inputError(CodeInvalidRule,
			"daily must contain exactly time and time_zone, with time HH:mm:ss and optional 1-3 fractional digits.")
	}
	if daily.TimeZone == "" {
		return DailySelector{}, inputError(CodeInvalidTimeZone, "time_zone must be a string.")
	}
	clock, err := dailyTime(daily.Time)
	if err != nil {
		return DailySelector{}, err
	}
	zone, err := CanonicalizeTimeZone(daily.TimeZone)
	if err != nil {
		return DailySelector{}, err
	}
	return DailySelector{Time: clock, TimeZone: zone}, nil
}

// WeeklySelector is the normalized weekly selector.
type WeeklySelector struct {
	// Time is the normalized HH:mm:ss.SSS local time.
	Time string
	// TimeZone is the canonical zone.
	TimeZone string
	// Weekdays are the unique ascending ISO weekdays.
	Weekdays []float64
}

// CreateWeeklyScheduleRecord creates a weekly wall-clock rule with a strictly
// future committed UTC target.
func CreateWeeklyScheduleRecord(id ScheduleID, prompt string, weekly WeeklyInput, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	parsed, err := ParseWeeklyInput(weekly)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if !timeutil.IsFourDigitYearInstant(now) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"Weekly creation time must be a representable four-digit-year UTC instant.")
	}
	scheduledAt, err := nextWeeklyTarget(parsed.Time, parsed.TimeZone, parsed.Weekdays, now, nil)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if scheduledAt == "" {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"No future weekly occurrence is representable as a four-digit-year UTC instant.")
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindWeekly, Title: normalizedTitle, Prompt: normalizedPrompt,
		Time: parsed.Time, TimeZone: parsed.TimeZone, Weekdays: parsed.Weekdays, ScheduledAt: scheduledAt,
	}, nil
}

// ParseWeeklyInput normalizes a weekly selector without calculating a new
// committed target.
func ParseWeeklyInput(weekly WeeklyInput) (WeeklySelector, error) {
	if weekly.Time == "" {
		return WeeklySelector{}, inputError(CodeInvalidRule,
			"weekly must contain exactly time, time_zone, and weekdays, with time HH:mm:ss and optional 1-3 fractional digits.")
	}
	clock, err := WeeklyTime(weekly.Time)
	if err != nil {
		return WeeklySelector{}, err
	}
	zone, err := CanonicalizeTimeZone(weekly.TimeZone)
	if err != nil {
		return WeeklySelector{}, err
	}
	weekdays, err := NormalizeWeekdays(weekly.Weekdays)
	if err != nil {
		return WeeklySelector{}, err
	}
	return WeeklySelector{Time: clock, TimeZone: zone, Weekdays: weekdays}, nil
}

// CreateCronScheduleRecord creates a cron wall-clock rule with a strictly
// future committed UTC target.
func CreateCronScheduleRecord(id ScheduleID, prompt string, cron CronInput, now int64, title string) (ScheduleRecord, error) {
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	parsed, err := ParseCronInput(cron)
	if err != nil {
		return ScheduleRecord{}, err
	}
	if !timeutil.IsFourDigitYearInstant(now) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"Cron creation time must be a representable four-digit-year UTC instant.")
	}
	rule, err := readRecurrence(timeutil.ParseCron(parsed.Expression, parsed.TimeZone), func(c *timeutil.Cron) *timeutil.Cron { return c })
	if err != nil {
		return ScheduleRecord{}, err
	}
	scheduledAt, ok, err := rule.Next(now)
	if err != nil {
		return ScheduleRecord{}, logErrorf("%v", err)
	}
	if !ok {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"No future cron occurrence is representable as a four-digit-year UTC instant.")
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindCron, Title: normalizedTitle, Prompt: normalizedPrompt,
		Expression: parsed.Expression, TimeZone: parsed.TimeZone, ScheduledAt: scheduledAt,
	}, nil
}

// CronSelector is the normalized cron selector.
type CronSelector struct {
	// Expression is the canonical five-field expression.
	Expression string
	// TimeZone is the canonical zone.
	TimeZone string
}

// ParseCronInput normalizes a cron selector without calculating a new
// committed target.
func ParseCronInput(cron CronInput) (CronSelector, error) {
	if cron.Expression == "" {
		return CronSelector{}, inputError(CodeInvalidRule,
			"cron must contain exactly expression and time_zone, with a five-field cron expression.")
	}
	expression, err := CanonicalizeCronExpression(cron.Expression)
	if err != nil {
		return CronSelector{}, err
	}
	zone, err := CanonicalizeTimeZone(cron.TimeZone)
	if err != nil {
		return CronSelector{}, err
	}
	return CronSelector{Expression: expression, TimeZone: zone}, nil
}

// readRecurrence maps a shared time-parser result into Schedule's public
// error vocabulary.
func readRecurrence[T any](result timeutil.RecurrenceResult[T], rule func(T) T) (T, error) {
	if result.Kind == timeutil.KindAccepted {
		return rule(result.Rule), nil
	}
	codes := map[timeutil.RecurrenceRejection]string{
		timeutil.RecurrenceSyntax:   CodeInvalidRule,
		timeutil.RecurrenceTimeZone: CodeInvalidTimeZone,
		timeutil.RecurrenceDensity:  CodeFrequencyTooHigh,
	}
	code, ok := codes[result.Reason]
	if !ok {
		code = CodeInvalidRule
	}
	cause, _ := result.Cause.(error)
	return *new(T), inputErrorCause(code, result.Detail, cause)
}

// CanonicalizeCronExpression canonicalizes one supported five-field Cron
// expression.
func CanonicalizeCronExpression(expression string) (string, error) {
	rule, err := readRecurrence(timeutil.ParseCron(expression, "UTC"), func(c *timeutil.Cron) *timeutil.Cron { return c })
	if err != nil {
		return "", err
	}
	return rule.Expression(), nil
}

// scheduledMessageFraming is the fixed model-facing origin line shared by
// one-shot and recurring reminder delivery.
const scheduledMessageFraming = "This is a scheduled message from the user"

// RenderReminderFraming renders the fixed model framing for one due reminder.
func RenderReminderFraming(id, prompt, scheduledAt string) string {
	return strings.Join([]string{
		"[SCHEDULE REMINDER]",
		scheduledMessageFraming,
		"schedule_id_json: " + encodeJSON(id),
		"occurrence_at: " + scheduledAt,
		"reminder_prompt_json: " + encodeJSON(prompt),
	}, "\n")
}

// ReminderFramingEntry is one admitted recurring reminder of a batch.
type ReminderFramingEntry struct {
	// ID is the schedule identity.
	ID string
	// Prompt is the stored instruction.
	Prompt string
	// OccurrenceAt is the accepted occurrence.
	OccurrenceAt string
}

// RenderRecurringReminderBatchFraming renders one recurring reminder batch in
// the supplied order.
func RenderRecurringReminderBatchFraming(reminders []ReminderFramingEntry) string {
	payload := make([]string, 0, len(reminders))
	for _, reminder := range reminders {
		payload = append(payload, `{"schedule_id":`+encodeJSON(reminder.ID)+
			`,"occurrence_at":`+encodeJSON(reminder.OccurrenceAt)+
			`,"reminder_prompt":`+encodeJSON(reminder.Prompt)+`}`)
	}
	return strings.Join([]string{
		"[SCHEDULE REMINDER BATCH]",
		scheduledMessageFraming,
		"reminders_json: [" + strings.Join(payload, ",") + "]",
	}, "\n")
}

// firstRecord freezes a record whose scheduledAt is the first occurrence of a
// prepared rule strictly after a time.
func firstRecord(id ScheduleID, title, prompt string, prepared *timeutil.RRule, now int64) (ScheduleRecord, error) {
	if !timeutil.IsFourDigitYearInstant(now) {
		return ScheduleRecord{}, inputError(CodeTimeOutOfRange,
			"The recurrence reference time is outside the supported range.")
	}
	scheduledAt, ok, err := prepared.Next(now)
	if err != nil {
		return ScheduleRecord{}, logErrorf("%v", err)
	}
	if !ok {
		return ScheduleRecord{}, inputError(CodeNotFuture, "rrule must contain an occurrence strictly in the future.")
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindRRule, Title: title, Prompt: prompt,
		RRule: prepared.Expression(), ScheduledAt: scheduledAt,
	}, nil
}

// NormalizeRRule validates and normalizes the supported RFC 5545 recurrence
// content.
func NormalizeRRule(value string) (string, error) {
	rule, err := readRecurrence(timeutil.ParseRRule(value, timeutil.RRuleParseOptions{}),
		func(r *timeutil.RRule) *timeutil.RRule { return r })
	if err != nil {
		return "", err
	}
	return rule.Expression(), nil
}

// CreateRRuleScheduleRecord creates one Host task record with its first
// committed occurrence.
func CreateRRuleScheduleRecord(id ScheduleID, title, prompt, rrule string, now int64) (ScheduleRecord, error) {
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	normalizedPrompt, err := normalizePrompt(prompt)
	if err != nil {
		return ScheduleRecord{}, err
	}
	prepared, err := readRecurrence(timeutil.ParseRRule(rrule, timeutil.RRuleParseOptions{RejectIneffectiveSetPositions: true}),
		func(r *timeutil.RRule) *timeutil.RRule { return r })
	if err != nil {
		return ScheduleRecord{}, err
	}
	return firstRecord(id, normalizedTitle, normalizedPrompt, prepared, now)
}

// RRuleChange are the supplied editable fields of an RRULE task.
type RRuleChange struct {
	// Title is the replacement title (nil keeps the stored one).
	Title *string
	// Prompt is the replacement prompt (nil keeps the stored one).
	Prompt *string
	// RRule is the replacement recurrence (nil keeps the stored one).
	RRule *string
}

// UpdateRRuleScheduleRecord updates descriptive fields and optionally
// recomputes the next occurrence.
func UpdateRRuleScheduleRecord(current ScheduleRecord, change RRuleChange, now int64, recompute bool) (ScheduleRecord, error) {
	title := current.Title
	if change.Title != nil {
		title = *change.Title
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	prompt := current.Prompt
	if change.Prompt != nil {
		prompt = *change.Prompt
	}
	normalizedPrompt := jsTrim(prompt)
	if normalizedPrompt == "" {
		return ScheduleRecord{}, inputError(CodeInvalidPrompt, "prompt must be non-empty after trimming.")
	}
	var prepared *timeutil.RRule
	if change.RRule == nil {
		prepared, err = readRecurrence(timeutil.ParseRRule(current.RRule, timeutil.RRuleParseOptions{}),
			func(r *timeutil.RRule) *timeutil.RRule { return r })
	} else {
		prepared, err = readRecurrence(timeutil.ParseRRule(*change.RRule, timeutil.RRuleParseOptions{RejectIneffectiveSetPositions: true}),
			func(r *timeutil.RRule) *timeutil.RRule { return r })
	}
	if err != nil {
		return ScheduleRecord{}, err
	}
	if recompute {
		return firstRecord(current.ID, normalizedTitle, normalizedPrompt, prepared, now)
	}
	updated := current
	updated.Title = normalizedTitle
	updated.Prompt = normalizedPrompt
	updated.RRule = prepared.Expression()
	return updated, nil
}

// ResolveRRuleOccurrence resolves the latest due occurrence and the first
// later occurrence without replaying a backlog.
func ResolveRRuleOccurrence(record ScheduleRecord, acceptedAt int64) (RecurringOccurrence, error) {
	decision, err := AcceptedDecision("rrule", acceptedAt)
	if err != nil {
		return RecurringOccurrence{}, err
	}
	savedTarget, ok := parseInstantMillis(record.ScheduledAt)
	if !ok {
		return RecurringOccurrence{}, logErrorf("rrule scheduledAt must be a representable instant")
	}
	if decision < savedTarget {
		return RecurringOccurrence{}, logErrorf("rrule dispatch cannot precede the active scheduledAt")
	}
	rule, err := readRecurrence(timeutil.ParseRRule(record.RRule, timeutil.RRuleParseOptions{}),
		func(r *timeutil.RRule) *timeutil.RRule { return r })
	if err != nil {
		return RecurringOccurrence{}, err
	}
	occurrence, err := rule.Resolve(record.ScheduledAt, decision)
	if err != nil {
		return RecurringOccurrence{}, logErrorf("%v", err)
	}
	return RecurringOccurrence{OccurrenceAt: occurrence.OccurrenceAt, NextScheduledAt: occurrence.NextScheduledAt}, nil
}

// decodeRRuleScheduleRecord decodes a current Host task record.
func decodeRRuleScheduleRecord(value map[string]json.RawMessage) (ScheduleRecord, error) {
	if !HasExactKeys(value, []string{"id", "kind", "title", "prompt", "rrule", "scheduledAt"}) {
		return ScheduleRecord{}, logErrorf("rrule schedule must contain exactly id, kind, title, prompt, rrule, and scheduledAt")
	}
	var titleValue, promptValue, rruleValue, idValue, instantValue any
	if err := decodeFields(value, map[string]*any{
		"title": &titleValue, "prompt": &promptValue, "rrule": &rruleValue,
		"id": &idValue, "scheduledAt": &instantValue,
	}); err != nil {
		return ScheduleRecord{}, err
	}
	title, err := DecodeStoredTitle(titleValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	prompt, promptOk := promptValue.(string)
	rrule, rruleOk := rruleValue.(string)
	if !promptOk || prompt == "" || jsTrim(prompt) != prompt {
		return ScheduleRecord{}, logErrorf("schedule prompt must be non-empty and already trimmed")
	}
	if !rruleOk {
		return ScheduleRecord{}, logErrorf("schedule rrule must be a string")
	}
	normalized, err := NormalizeRRule(rrule)
	if err != nil {
		return ScheduleRecord{}, logErrorf("invalid schedule rrule: %v", err)
	}
	if normalized != rrule {
		return ScheduleRecord{}, logErrorf("schedule rrule must be normalized")
	}
	id, err := DecodeID(idValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	instant, err := DecodeInstant(instantValue)
	if err != nil {
		return ScheduleRecord{}, err
	}
	return ScheduleRecord{
		ID: string(id), Kind: KindRRule, Title: title, Prompt: prompt, RRule: rrule, ScheduledAt: instant,
	}, nil
}

// FormatScheduleLocalTime renders an instant in the authoritative zone of any
// timing kind; elapsed and absolute rules use UTC.
func FormatScheduleLocalTime(record ScheduleRecord, instant string) (string, error) {
	timeZone := "UTC"
	switch {
	case record.Kind == KindRRule:
		rule, err := readRecurrence(timeutil.ParseRRule(record.RRule, timeutil.RRuleParseOptions{}),
			func(r *timeutil.RRule) *timeutil.RRule { return r })
		if err != nil {
			return "", err
		}
		timeZone = rule.TimeZone()
	case record.TimeZone != "":
		timeZone = record.TimeZone
	}
	epoch, ok := parseInstantMillis(instant)
	if !ok {
		return "", logErrorf("schedule instant must be a RFC 3339 UTC instant")
	}
	loc, err := loadZone(timeZone)
	if err != nil {
		return "", err
	}
	// Temporal renders a ZonedDateTime with its numeric offset
	// (`timeZoneName: 'never'` drops only the bracketed zone annotation).
	return stdtime.UnixMilli(epoch).In(loc).Format("2006-01-02T15:04:05-07:00"), nil
}
