// Port of DSH packages/schedule/schedule/src/update.ts.
//
// Typed timing construction and edits shared by all Schedule management
// callers.

package schedule

import (
	"encoding/json"
	"strings"
)

// timingSelector names the single member each timing kind carries.
func timingSelector(kind string) (string, bool) {
	switch kind {
	case KindAfter:
		return "after_seconds", true
	case KindAt:
		return "at", true
	case KindEvery:
		return "every_seconds", true
	case KindDaily:
		return "daily", true
	case KindWeekly:
		return "weekly", true
	case KindCron:
		return "cron", true
	case KindRRule:
		return "rrule", true
	}
	return "", false
}

// timingFields returns the received members of a timing value, rebuilding them
// from the decoded struct when the caller constructed it in Go.
func timingFields(value ScheduleTiming) (map[string]json.RawMessage, error) {
	if value.Raw != nil {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(value.Raw, &fields); err != nil || fields == nil {
			return nil, inputError(CodeInvalidRule, "timing must contain exactly kind and its matching selector.")
		}
		return fields, nil
	}
	encoded, err := json.Marshal(struct {
		Kind         string          `json:"kind"`
		AfterSeconds *float64        `json:"after_seconds,omitempty"`
		At           json.RawMessage `json:"at,omitempty"`
		EverySeconds *float64        `json:"every_seconds,omitempty"`
		Daily        *DailyInput     `json:"daily,omitempty"`
		Weekly       *WeeklyInput    `json:"weekly,omitempty"`
		Cron         *CronInput      `json:"cron,omitempty"`
		RRule        *string         `json:"rrule,omitempty"`
	}{value.Kind, value.AfterSeconds, value.At, value.EverySeconds, value.Daily, value.Weekly, value.Cron, value.RRule})
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// validateTiming reads exactly one matching timing payload at the untrusted
// management boundary.
func validateTiming(value ScheduleTiming) (ScheduleTiming, error) {
	selector, known := timingSelector(value.Kind)
	fields, err := timingFields(value)
	if err != nil {
		return ScheduleTiming{}, err
	}
	if !known || !HasExactKeys(fields, []string{"kind", selector}) {
		return ScheduleTiming{}, inputError(CodeInvalidRule, "timing must contain exactly kind and its matching selector.")
	}
	return value, nil
}

// CreateScheduleRecord constructs a current record with one authoritative
// timing kind and a future committed target.
func CreateScheduleRecord(id ScheduleID, title, prompt string, value ScheduleTiming, now int64) (ScheduleRecord, error) {
	timing, err := validateTiming(value)
	if err != nil {
		return ScheduleRecord{}, err
	}
	switch timing.Kind {
	case KindAfter:
		return CreateAfterScheduleRecord(id, prompt, numberOrZero(timing.AfterSeconds), now, title)
	case KindAt:
		return CreateAtScheduleRecord(id, prompt, timing.At, now, title)
	case KindEvery:
		return CreateEveryScheduleRecord(id, prompt, numberOrZero(timing.EverySeconds), now, title)
	case KindDaily:
		if timing.Daily == nil {
			return ScheduleRecord{}, inputError(CodeInvalidRule, "daily must contain exactly time and time_zone, with time HH:mm:ss and optional 1-3 fractional digits.")
		}
		return CreateDailyScheduleRecord(id, prompt, *timing.Daily, now, title)
	case KindWeekly:
		if timing.Weekly == nil {
			return ScheduleRecord{}, inputError(CodeInvalidRule, "weekly must contain exactly time, time_zone, and weekdays, with time HH:mm:ss and optional 1-3 fractional digits.")
		}
		return CreateWeeklyScheduleRecord(id, prompt, *timing.Weekly, now, title)
	case KindCron:
		if timing.Cron == nil {
			return ScheduleRecord{}, inputError(CodeInvalidRule, "cron must contain exactly expression and time_zone, with a five-field cron expression.")
		}
		return CreateCronScheduleRecord(id, prompt, *timing.Cron, now, title)
	default:
		if timing.RRule == nil {
			return ScheduleRecord{}, inputError(CodeInvalidRule, "timing must contain exactly kind and its matching selector.")
		}
		return CreateRRuleScheduleRecord(id, title, prompt, *timing.RRule, now)
	}
}

// numberOrZero reads an optional numeric selector (absent reads as NaN).
func numberOrZero(value *float64) float64 {
	if value == nil {
		return jsNaN()
	}
	return *value
}

// TimingOf expresses a record's rule as editable timing; a one-shot retains
// its committed absolute target.
func TimingOf(record ScheduleRecord) (ScheduleTiming, error) {
	switch record.Kind {
	case KindAfter, KindAt:
		at, err := json.Marshal(record.ScheduledAt)
		if err != nil {
			return ScheduleTiming{}, err
		}
		return ScheduleTiming{Kind: KindAt, At: at}, nil
	case KindEvery:
		seconds := 0.0
		if record.EverySeconds != nil {
			seconds = *record.EverySeconds
		}
		return ScheduleTiming{Kind: KindEvery, EverySeconds: &seconds}, nil
	case KindDaily:
		return ScheduleTiming{Kind: KindDaily, Daily: &DailyInput{Time: record.Time, TimeZone: record.TimeZone}}, nil
	case KindWeekly:
		weekdays := make([]any, len(record.Weekdays))
		for index, weekday := range record.Weekdays {
			weekdays[index] = weekday
		}
		return ScheduleTiming{
			Kind:   KindWeekly,
			Weekly: &WeeklyInput{Time: record.Time, TimeZone: record.TimeZone, Weekdays: weekdays},
		}, nil
	case KindCron:
		return ScheduleTiming{Kind: KindCron, Cron: &CronInput{Expression: record.Expression, TimeZone: record.TimeZone}}, nil
	default:
		rule := record.RRule
		return ScheduleTiming{Kind: KindRRule, RRule: &rule}, nil
	}
}

// normalizedTiming is the comparable form of one timing selector.
type normalizedTiming struct {
	Kind       string
	At         int64
	Seconds    float64
	Time       string
	TimeZone   string
	Weekdays   string
	Expression string
	RRule      string
	hasAt      bool
}

// equal reports whether two normalized selectors are deep-equal, as DSH's
// isDeepStrictEqual decides a changed rule.
func (n normalizedTiming) equal(other normalizedTiming) bool {
	return n == other
}

// normalizeTiming normalizes timing for equivalence before calculating any new
// target.
func normalizeTiming(value ScheduleTiming) (normalizedTiming, error) {
	timing, err := validateTiming(value)
	if err != nil {
		return normalizedTiming{}, err
	}
	switch timing.Kind {
	case KindAfter:
		return normalizedTiming{Kind: KindAfter, Seconds: numberOrZero(timing.AfterSeconds)}, nil
	case KindAt:
		epoch, err := ParseAtInput(timing.At)
		if err != nil {
			return normalizedTiming{}, err
		}
		return normalizedTiming{Kind: KindAt, At: epoch, hasAt: true}, nil
	case KindEvery:
		return normalizedTiming{Kind: KindEvery, Seconds: numberOrZero(timing.EverySeconds)}, nil
	case KindDaily:
		if timing.Daily == nil {
			return normalizedTiming{}, inputError(CodeInvalidRule, "daily must contain exactly time and time_zone, with time HH:mm:ss and optional 1-3 fractional digits.")
		}
		parsed, err := ParseDailyInput(*timing.Daily)
		if err != nil {
			return normalizedTiming{}, err
		}
		return normalizedTiming{Kind: KindDaily, Time: parsed.Time, TimeZone: parsed.TimeZone}, nil
	case KindWeekly:
		if timing.Weekly == nil {
			return normalizedTiming{}, inputError(CodeInvalidRule, "weekly must contain exactly time, time_zone, and weekdays, with time HH:mm:ss and optional 1-3 fractional digits.")
		}
		parsed, err := ParseWeeklyInput(*timing.Weekly)
		if err != nil {
			return normalizedTiming{}, err
		}
		parts := make([]string, len(parsed.Weekdays))
		for index, weekday := range parsed.Weekdays {
			parts[index] = jsNumber(weekday)
		}
		return normalizedTiming{Kind: KindWeekly, Time: parsed.Time, TimeZone: parsed.TimeZone, Weekdays: strings.Join(parts, ",")}, nil
	case KindCron:
		if timing.Cron == nil {
			return normalizedTiming{}, inputError(CodeInvalidRule, "cron must contain exactly expression and time_zone, with a five-field cron expression.")
		}
		parsed, err := ParseCronInput(*timing.Cron)
		if err != nil {
			return normalizedTiming{}, err
		}
		return normalizedTiming{Kind: KindCron, Expression: parsed.Expression, TimeZone: parsed.TimeZone}, nil
	default:
		if timing.RRule == nil {
			return normalizedTiming{}, inputError(CodeInvalidRule, "timing must contain exactly kind and its matching selector.")
		}
		normalized, err := NormalizeRRule(*timing.RRule)
		if err != nil {
			return normalizedTiming{}, err
		}
		return normalizedTiming{Kind: KindRRule, RRule: normalized}, nil
	}
}

// UpdateScheduleRecord keeps unchanged timing and committed targets, or
// re-arms through the same constructor as creation.
func UpdateScheduleRecord(current ScheduleRecord, patch SchedulePatch, now int64, resume bool) (ScheduleRecord, error) {
	title := current.Title
	if patch.Title != nil {
		title = *patch.Title
	}
	normalizedTitle, err := ScheduleTitle(title)
	if err != nil {
		return ScheduleRecord{}, err
	}
	prompt := current.Prompt
	if patch.Prompt != nil {
		prompt = *patch.Prompt
	}
	if jsTrim(prompt) == "" {
		return ScheduleRecord{}, inputError(CodeInvalidPrompt, "prompt must be non-empty after trimming.")
	}
	currentTiming, err := TimingOf(current)
	if err != nil {
		return ScheduleRecord{}, err
	}
	timing := currentTiming
	changed := false
	if patch.Timing != nil {
		timing = *patch.Timing
		normalizedPatch, err := normalizeTiming(timing)
		if err != nil {
			return ScheduleRecord{}, err
		}
		normalizedCurrent, err := normalizeTiming(currentTiming)
		if err != nil {
			return ScheduleRecord{}, err
		}
		changed = !normalizedPatch.equal(normalizedCurrent)
	}
	resumeFailure := func(err error) error {
		if resume && !changed {
			if input, ok := err.(*ScheduleInputError); ok && input.Code == CodeNotFuture {
				return inputError(CodeNotFuture,
					"This task has no future occurrence. Set a future schedule before resuming it.")
			}
		}
		return err
	}
	if current.Kind == KindRRule && timing.Kind == KindRRule {
		change := RRuleChange{Title: &normalizedTitle, Prompt: &prompt}
		if changed {
			change.RRule = timing.RRule
		}
		record, err := UpdateRRuleScheduleRecord(current, change, now, changed || resume)
		if err != nil {
			return ScheduleRecord{}, resumeFailure(err)
		}
		return record, nil
	}
	if changed || resume {
		record, err := CreateScheduleRecord(current.ID, normalizedTitle, prompt, timing, now)
		if err != nil {
			return ScheduleRecord{}, resumeFailure(err)
		}
		return record, nil
	}
	if title == current.Title && jsTrim(prompt) == current.Prompt {
		return current, nil
	}
	updated := current
	updated.Title = normalizedTitle
	updated.Prompt = jsTrim(prompt)
	return updated, nil
}
