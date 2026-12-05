// Port of DSH packages/experimental/tool-session-query/src/input.ts.
//
// Model argument schemas, normalization, and filter construction.

package toolsessionquery

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// SessionSearchArgs is one `session_search` call (nil = omitted).
type SessionSearchArgs struct {
	Query               string    `json:"query"`
	SessionIDs          *[]string `json:"session_ids"`
	CreatedAtFrom       *string   `json:"created_at_from"`
	CreatedAtTo         *string   `json:"created_at_to"`
	ParentSessionIDs    *[]string `json:"parent_session_ids"`
	IncludeRootSessions *bool     `json:"include_root_sessions"`
	Availability        *[]string `json:"availability"`
	EventSeqFrom        *float64  `json:"event_seq_from"`
	EventSeqTo          *float64  `json:"event_seq_to"`
	EventTimeFrom       *string   `json:"event_time_from"`
	EventTimeTo         *string   `json:"event_time_to"`
	EventTypes          *[]string `json:"event_types"`
	EventSurfaces       *[]string `json:"event_surfaces"`
}

// eventFilterInput is the shared event-filter input.
type eventFilterInput struct {
	seqFrom    *float64
	seqTo      *float64
	timeFrom   *string
	timeTo     *string
	eventTypes *[]string
	surfaces   *[]string
}

func stringArray(description string) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"}, Description: description}
}

func enumArray(description string, values ...any) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string", Enum: values}, Description: description}
}

// sessionSearchParameters is the `session_search` schema.
var sessionSearchParameters = tools.ParameterSchemaSpec{
	tools.Prop("query", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Literal full-text query over prior session history."}),
	tools.Prop("session_ids", stringArray("Optional session ids to include.")),
	tools.Prop("created_at_from", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 creation-time lower bound."}),
	tools.Prop("created_at_to", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 creation-time upper bound."}),
	tools.Prop("parent_session_ids", stringArray("Optional direct parent session ids.")),
	tools.Prop("include_root_sessions", tools.ValueSchemaSpec{Type: "boolean", Description: "Include sessions with no parent in the parent filter."}),
	tools.Prop("availability", enumArray("Require at least one selected source availability.", "live", "persisted")),
	tools.Prop("event_seq_from", tools.ValueSchemaSpec{Type: "integer", Description: "Inclusive event sequence lower bound."}),
	tools.Prop("event_seq_to", tools.ValueSchemaSpec{Type: "integer", Description: "Inclusive event sequence upper bound."}),
	tools.Prop("event_time_from", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 event-time lower bound."}),
	tools.Prop("event_time_to", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 event-time upper bound."}),
	tools.Prop("event_types", stringArray("Event types to include.")),
	tools.Prop("event_surfaces", enumArray("Event surfaces to include.", "current", "shadowed", "log-only")),
}

// eventSearchParameters is the `session_event_search` schema.
var eventSearchParameters = tools.ParameterSchemaSpec{
	tools.Prop("session_id", tools.ValueSchemaSpec{Type: "string", Description: "Target session id. Omit for the current session."}),
	tools.Prop("query", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Literal full-text query over the target session."}),
	tools.Prop("seq_from", tools.ValueSchemaSpec{Type: "integer", Description: "Inclusive event sequence lower bound."}),
	tools.Prop("seq_to", tools.ValueSchemaSpec{Type: "integer", Description: "Inclusive event sequence upper bound."}),
	tools.Prop("time_from", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 event-time lower bound."}),
	tools.Prop("time_to", tools.ValueSchemaSpec{Type: "string", Description: "Inclusive timezone-qualified ISO 8601 event-time upper bound."}),
	tools.Prop("event_types", stringArray("Event types to include.")),
	tools.Prop("surfaces", enumArray("Event surfaces to include.", "current", "shadowed", "log-only")),
}

// targetSessionParameter is the shared optional `session_id` property.
func targetSessionParameter() tools.ParameterProperty {
	return tools.Prop("session_id", tools.ValueSchemaSpec{Type: "string", Description: "Target session id. Omit for the current session."})
}

// stringPointers converts values to filter values (non-null).
func stringPointers(values []string) []*string {
	out := make([]*string, len(values))
	for index := range values {
		value := values[index]
		out[index] = &value
	}
	return out
}

// buildSessionFilters compiles the id, created-at, and availability filters.
func buildSessionFilters(args SessionSearchArgs) ([]sq.SessionResultFilter, error) {
	filters := []sq.SessionResultFilter{}
	if args.SessionIDs != nil {
		if err := assertNonEmptyArray("session_ids", len(*args.SessionIDs)); err != nil {
			return nil, err
		}
		filters = append(filters, sq.SessionResultFilter{Kind: sq.FilterID, Values: stringPointers(*args.SessionIDs)})
	}
	created, err := timestampRange("created_at", args.CreatedAtFrom, args.CreatedAtTo)
	if err != nil {
		return nil, err
	}
	if created != nil {
		filters = append(filters, sq.SessionResultFilter{Kind: sq.FilterCreatedAt, SessionResultRange: *created})
	}
	if args.Availability != nil {
		if err := assertNonEmptyArray("availability", len(*args.Availability)); err != nil {
			return nil, err
		}
		filters = append(filters, sq.SessionResultFilter{Kind: sq.FilterAvailability, Values: stringPointers(*args.Availability)})
	}
	return filters, nil
}

// materializeParentSessionIDs deduplicates the requested parents (nil =
// omitted).
func materializeParentSessionIDs(values *[]string) ([]session.SessionID, error) {
	if values == nil {
		return nil, nil
	}
	if err := assertNonEmptyArray("parent_session_ids", len(*values)); err != nil {
		return nil, err
	}
	seen := map[session.SessionID]bool{}
	ids := []session.SessionID{}
	for _, value := range *values {
		id := session.SessionID(value)
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// buildEventFilters compiles the seq, time, type, and surface filters.
func buildEventFilters(input eventFilterInput) ([]sq.SessionEventMetadataFilter, error) {
	filters := []sq.SessionEventMetadataFilter{}
	seq, err := sequenceRange(input.seqFrom, input.seqTo)
	if err != nil {
		return nil, err
	}
	if seq.From != nil || seq.To != nil {
		filters = append(filters, sq.SessionEventMetadataFilter{Kind: sq.FilterSeq, SessionResultRange: seq})
	}
	timeRange, err := timestampRange("time", input.timeFrom, input.timeTo)
	if err != nil {
		return nil, err
	}
	if timeRange != nil {
		filters = append(filters, sq.SessionEventMetadataFilter{Kind: sq.FilterTime, SessionResultRange: *timeRange})
	}
	if input.eventTypes != nil {
		if err := assertNonEmptyArray("event_types", len(*input.eventTypes)); err != nil {
			return nil, err
		}
		filters = append(filters, sq.SessionEventMetadataFilter{Kind: sq.FilterType, Values: append([]string{}, *input.eventTypes...)})
	}
	if input.surfaces != nil {
		if err := assertNonEmptyArray("surfaces", len(*input.surfaces)); err != nil {
			return nil, err
		}
		filters = append(filters, sq.SessionEventMetadataFilter{Kind: sq.FilterSurface, Values: append([]string{}, *input.surfaces...)})
	}
	return filters, nil
}

// isJSWhitespace is the ECMAScript WhiteSpace and LineTerminator set (`\s`).
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// normalizeQuery trims and collapses whitespace, rejecting empty or NUL text.
func normalizeQuery(value string) (string, error) {
	fields := strings.FieldsFunc(value, isJSWhitespace)
	query := strings.Join(fields, " ")
	if len(query) == 0 {
		return "", sq.NewSessionQueryError("session-search query must contain non-whitespace text", sq.CodeInvalidQuery, nil)
	}
	if strings.ContainsRune(query, 0) {
		return "", sq.NewSessionQueryError("session-search query must not contain NUL", sq.CodeInvalidQuery, nil)
	}
	return query, nil
}

// sequenceRange validates an inclusive seq range (nil = unbounded).
func sequenceRange(from, to *float64) (sq.SessionResultRange, error) {
	if from != nil {
		if err := assertNonNegativeSafeInteger("sequence lower bound", *from); err != nil {
			return sq.SessionResultRange{}, err
		}
	}
	if to != nil {
		if err := assertNonNegativeSafeInteger("sequence upper bound", *to); err != nil {
			return sq.SessionResultRange{}, err
		}
	}
	if from != nil && to != nil && *from > *to {
		return sq.SessionResultRange{}, invalidRange("sequence", "from must be less than or equal to to")
	}
	result := sq.SessionResultRange{}
	if from != nil {
		value := *from
		result.From = &value
	}
	if to != nil {
		value := *to
		result.To = &value
	}
	return result, nil
}

// timestampRange compiles one optional timestamp range (nil = no range).
func timestampRange(name string, from, to *string) (*sq.SessionResultRange, error) {
	if from == nil && to == nil {
		return nil, nil
	}
	var fromTimestamp, toTimestamp *exactTimestamp
	if from != nil {
		parsed, err := parseIsoTimestamp(name+"_from", *from)
		if err != nil {
			return nil, err
		}
		fromTimestamp = &parsed
	}
	if to != nil {
		parsed, err := parseIsoTimestamp(name+"_to", *to)
		if err != nil {
			return nil, err
		}
		toTimestamp = &parsed
	}
	if fromTimestamp != nil && toTimestamp != nil && compareTimestamps(*fromTimestamp, *toTimestamp) > 0 {
		return nil, invalidRange(name, "from must be less than or equal to to")
	}
	result := &sq.SessionResultRange{}
	if fromTimestamp != nil {
		value := timestampLowerBound(*fromTimestamp)
		result.From = &value
	}
	if toTimestamp != nil {
		value := timestampUpperBound(*toTimestamp)
		result.To = &value
	}
	return result, nil
}

var isoTimestamp = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|([+-])(\d{2}):(\d{2}))$`)

// exactTimestamp is an instant split into whole epoch milliseconds and the
// canonical decimal digits strictly below one millisecond (no trailing zeroes).
type exactTimestamp struct {
	millisecond float64
	remainder   string
}

// parseIsoTimestamp parses one timezone-qualified ISO 8601 timestamp exactly.
func parseIsoTimestamp(name, value string) (exactTimestamp, error) {
	match := isoTimestamp.FindStringSubmatch(value)
	if match == nil {
		return exactTimestamp{}, invalidRange(name, "must be an ISO 8601 timestamp with Z or a numeric offset")
	}
	number := func(text string) int {
		if text == "" {
			return 0
		}
		parsed, _ := strconv.Atoi(text)
		return parsed
	}
	year, month, day := number(match[1]), number(match[2]), number(match[3])
	hour, minute, second := number(match[4]), number(match[5]), number(match[6])
	offsetHour, offsetMinute := number(match[10]), number(match[11])
	if month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) ||
		hour > 23 || minute > 59 || second > 59 || offsetHour > 23 || offsetMinute > 59 {
		return exactTimestamp{}, invalidRange(name, "must be a valid ISO 8601 timestamp")
	}
	fraction := match[7]
	millisecondDigits := fraction
	if len(millisecondDigits) > 3 {
		millisecondDigits = millisecondDigits[:3]
	}
	millisecondDigits += strings.Repeat("0", 3-len(millisecondDigits))
	// DSH: Date.parse of the normalized `YYYY-MM-DDTHH:MM:SS.mmm<zone>` form.
	instant := time.Date(year, time.Month(month), day, hour, minute, second, number(millisecondDigits)*int(time.Millisecond), time.UTC)
	timestamp := instant.UnixMilli()
	if match[8] != "Z" {
		offset := int64(offsetHour*60+offsetMinute) * 60_000
		if match[9] == "+" {
			timestamp -= offset
		} else {
			timestamp += offset
		}
	}
	if math.Abs(float64(timestamp)) > maxSafeInteger {
		return exactTimestamp{}, invalidRange(name, "must be a valid ISO 8601 timestamp")
	}
	remainder := ""
	if len(fraction) > 3 {
		remainder = strings.TrimRight(fraction[3:], "0")
	}
	return exactTimestamp{millisecond: float64(timestamp), remainder: remainder}, nil
}

// compareTimestamps orders two exact instants.
func compareTimestamps(left, right exactTimestamp) int {
	if left.millisecond != right.millisecond {
		if left.millisecond < right.millisecond {
			return -1
		}
		return 1
	}
	length := max(len(left.remainder), len(right.remainder))
	for index := range length {
		leftDigit, rightDigit := byte('0'), byte('0')
		if index < len(left.remainder) {
			leftDigit = left.remainder[index]
		}
		if index < len(right.remainder) {
			rightDigit = right.remainder[index]
		}
		if leftDigit != rightDigit {
			if leftDigit < rightDigit {
				return -1
			}
			return 1
		}
	}
	return 0
}

// timestampLowerBound is the smallest number not below the exact instant.
func timestampLowerBound(timestamp exactTimestamp) float64 {
	if timestamp.remainder == "" {
		return timestamp.millisecond
	}
	return math.Nextafter(timestamp.millisecond, math.Inf(1))
}

// timestampUpperBound is the largest number not above the exact instant.
func timestampUpperBound(timestamp exactTimestamp) float64 {
	if timestamp.remainder == "" {
		return timestamp.millisecond
	}
	return math.Nextafter(timestamp.millisecond+1, math.Inf(-1))
}

func daysInMonth(year, month int) int {
	if month == 2 {
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
	switch month {
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

func invalidRange(name, detail string) error {
	return sq.NewSessionQueryError("session "+name+" range "+detail, sq.CodeInvalidFilter, nil)
}

// maxSafeInteger is JS `Number.MAX_SAFE_INTEGER`.
const maxSafeInteger = 9007199254740991

// isSafeInteger is JS `Number.isSafeInteger`.
func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

func assertNonNegativeSafeInteger(name string, value float64) error {
	if !isSafeInteger(value) || value < 0 {
		return sq.NewSessionQueryError(name+" must be a non-negative safe integer", sq.CodeInvalidFilter, nil)
	}
	return nil
}

func assertNonEmptyArray(name string, length int) error {
	if length == 0 {
		return sq.NewSessionQueryError(name+" must contain at least one value when supplied", sq.CodeInvalidFilter, nil)
	}
	return nil
}
