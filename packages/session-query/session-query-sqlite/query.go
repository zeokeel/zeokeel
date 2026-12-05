// Port of DSH packages/session-query/session-query-sqlite/src/query.ts:
// request normalization, parameterized predicates, and result presentation.

package sessionquerysqlite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// FtsHighlightStart is the collision-free marker inserted before an FTS5
// match by `highlight()`.
const FtsHighlightStart = "﷐"

// FtsHighlightEnd is the collision-free marker inserted after an FTS5 match.
const FtsHighlightEnd = "﷑"

// SqliteMaxPageLimit is the largest page size whose internal lookahead
// remains an exact SQLite integer binding.
const SqliteMaxPageLimit = session.MaxSafeInteger - 1

// SqlitePortableVariableLimit is the portable host-parameter ceiling.
const SqlitePortableVariableLimit = 32_766

// SqliteFts5OuterPredicateLimit is the supported outer-predicate budget that
// keeps SQLite FTS5 MATCH usable.
const SqliteFts5OuterPredicateLimit = 14

// AssertPortableBindingCount rejects prospective binding growth beyond the
// portable ceiling.
func AssertPortableBindingCount(count int) error {
	if count > SqlitePortableVariableLimit {
		return sq.NewSessionQueryError(fmt.Sprintf("session-search request exceeds SQLite's portable %d-variable limit; reduce filter values", SqlitePortableVariableLimit), sq.CodeInvalidFilter, nil)
	}
	return nil
}

// AssertFts5OuterPredicateCount rejects compiled outer predicates beyond the
// supported FTS5 planner budget.
func AssertFts5OuterPredicateCount(count int) error {
	if count > SqliteFts5OuterPredicateLimit {
		return sq.NewSessionQueryError(fmt.Sprintf("session-search request exceeds the supported SQLite FTS5 outer-predicate budget of %d; reduce filters", SqliteFts5OuterPredicateLimit), sq.CodeInvalidFilter, nil)
	}
	return nil
}

// QueryLimits are the limit defaults needed to normalize a search request.
type QueryLimits struct {
	DefaultLimit int
	MaxLimit     int
}

// NormalizedSessionRequest is a normalized cross-session request.
type NormalizedSessionRequest struct {
	Query          string
	SessionFilters []sq.SessionResultFilter
	EventFilters   []sq.SessionEventMetadataFilter
	Limit          int
	Cursor         sq.SessionSearchCursor
}

// NormalizedEventRequest is a normalized within-session request.
type NormalizedEventRequest struct {
	SessionID session.SessionID
	Query     string
	Filters   []sq.SessionEventMetadataFilter
	Limit     int
	Cursor    sq.SessionSearchCursor
}

// SqlWhere is one parameterized SQL predicate fragment.
type SqlWhere struct {
	// SQL is the fragment without the leading `WHERE`.
	SQL string
	// Params are the bindings in placeholder order.
	Params []any
	// PredicateCount is the number of compiled predicates in SQL.
	PredicateCount int
}

// NormalizeSessionRequest validates and canonicalizes a cross-session request.
func NormalizeSessionRequest(request sq.SessionSearchRequest, limits QueryLimits) (NormalizedSessionRequest, error) {
	sessionFilters, err := sq.MaterializeSessionResultFilters(request.SessionFilters)
	if err != nil {
		return NormalizedSessionRequest{}, err
	}
	eventFilters, err := materializeMetadataFilters(request.EventFilters)
	if err != nil {
		return NormalizedSessionRequest{}, err
	}
	query, err := normalizeQuery(request.Query)
	if err != nil {
		return NormalizedSessionRequest{}, err
	}
	limit, err := normalizeLimit(request.Limit, limits)
	if err != nil {
		return NormalizedSessionRequest{}, err
	}
	return NormalizedSessionRequest{Query: query, SessionFilters: sessionFilters, EventFilters: eventFilters, Limit: limit, Cursor: request.Cursor}, nil
}

// NormalizeEventRequest validates and canonicalizes a within-session request.
func NormalizeEventRequest(request sq.SessionEventSearchRequest, limits QueryLimits) (NormalizedEventRequest, error) {
	filters, err := materializeMetadataFilters(request.Filters)
	if err != nil {
		return NormalizedEventRequest{}, err
	}
	query, err := normalizeQuery(request.Query)
	if err != nil {
		return NormalizedEventRequest{}, err
	}
	limit, err := normalizeLimit(request.Limit, limits)
	if err != nil {
		return NormalizedEventRequest{}, err
	}
	return NormalizedEventRequest{SessionID: request.SessionID, Query: query, Filters: filters, Limit: limit, Cursor: request.Cursor}, nil
}

// BuildSessionWhere compiles logical-session predicates against
// selected-document columns.
func BuildSessionWhere(filters []sq.SessionResultFilter) (SqlWhere, error) {
	clauses := []string{}
	params := []any{}
	var err error
	for _, filter := range filters {
		switch filter.Kind {
		case sq.FilterID:
			clauses, params, err = addList(clauses, params, "session_id", derefStrings(filter.Values))
		case sq.FilterCwd:
			clauses, params, err = addNullableList(clauses, params, "cwd", filter.Values)
		case sq.FilterCreatedAt:
			clauses, params, err = addRange(clauses, params, "created_at", filter.SessionResultRange)
		case sq.FilterParent:
			clauses, params, err = addNullableList(clauses, params, "parent_session", filter.Values)
		case sq.FilterAvailability:
			availability := []string{}
			for _, value := range derefStrings(filter.Values) {
				if !slices.Contains(availability, value) {
					availability = append(availability, value)
				}
			}
			if len(availability) == 0 {
				clauses = append(clauses, "0")
			} else if len(availability) == 1 {
				switch availability[0] {
				case "live":
					clauses = append(clauses, "live = 1")
				case "persisted":
					clauses = append(clauses, "persisted = 1")
				default:
					return SqlWhere{}, sq.NewSessionQueryError(fmt.Sprintf("session availability filter contains unknown value \"%s\"", availability[0]), sq.CodeInvalidFilter, nil)
				}
			}
		default:
			return SqlWhere{}, unknownFilter(filter.Kind)
		}
		if err != nil {
			return SqlWhere{}, err
		}
	}
	if err := AssertFts5OuterPredicateCount(len(clauses)); err != nil {
		return SqlWhere{}, err
	}
	return SqlWhere{SQL: strings.Join(clauses, " AND "), Params: params, PredicateCount: len(clauses)}, nil
}

// BuildEventWhere compiles event metadata predicates against
// selected-document columns.
func BuildEventWhere(filters []sq.SessionEventMetadataFilter) (SqlWhere, error) {
	clauses := []string{}
	params := []any{}
	var err error
	for _, filter := range filters {
		switch filter.Kind {
		case sq.FilterSeq:
			clauses, params, err = addRange(clauses, params, "seq", filter.SessionResultRange)
		case sq.FilterTime:
			clauses, params, err = addRange(clauses, params, "time", filter.SessionResultRange)
		case sq.FilterType:
			clauses, params, err = addList(clauses, params, "type", filter.Values)
		case sq.FilterSurface:
			clauses, params, err = addList(clauses, params, "surface", filter.Values)
		default:
			return SqlWhere{}, unknownFilter(filter.Kind)
		}
		if err != nil {
			return SqlWhere{}, err
		}
	}
	if err := AssertFts5OuterPredicateCount(len(clauses)); err != nil {
		return SqlWhere{}, err
	}
	return SqlWhere{SQL: strings.Join(clauses, " AND "), Params: params, PredicateCount: len(clauses)}, nil
}

// QuoteFtsData quotes caller text as one FTS5 phrase so query syntax
// remains inert data.
func QuoteFtsData(query string) string {
	return `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
}

// SanitizeFtsText maps NUL and the reserved highlight markers to U+FFFD
// before text enters FTS5 or MATCH.
func SanitizeFtsText(text string) string {
	return strings.NewReplacer("\x00", "�", FtsHighlightStart, "�", FtsHighlightEnd, "�").Replace(text)
}

// jsJSON is JSON.stringify (no HTML escaping).
func jsJSON(value any) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buf.String(), "\n")
}

// orderedObject is a JS object literal with member order.
type orderedObject []struct {
	key   string
	value any
}

func (o orderedObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, member := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(jsJSON(member.key))
		buf.WriteByte(':')
		buf.WriteString(jsJSON(member.value))
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func object(pairs ...any) orderedObject {
	out := orderedObject{}
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, struct {
			key   string
			value any
		}{pairs[i].(string), pairs[i+1]})
	}
	return out
}

// RequestFingerprintSessions is the stable normalized request identity
// stored in opaque cross-session cursors.
func RequestFingerprintSessions(request NormalizedSessionRequest) string {
	sessionFilters := make([]filterShape, len(request.SessionFilters))
	for i, filter := range request.SessionFilters {
		sessionFilters[i] = filterShape{kind: filter.Kind, values: filter.Values, hasValues: filter.Values != nil, rng: filter.SessionResultRange}
	}
	return jsJSON(object("scope", "sessions", "query", request.Query,
		"sessionFilters", canonicalFilters(sessionFilters), "eventFilters", canonicalFilters(eventShapes(request.EventFilters)), "limit", request.Limit))
}

// RequestFingerprintEvents is the stable normalized request identity stored
// in opaque within-session cursors.
func RequestFingerprintEvents(request NormalizedEventRequest) string {
	return jsJSON(object("scope", "events", "sessionId", string(request.SessionID), "query", request.Query,
		"filters", canonicalFilters(eventShapes(request.Filters)), "limit", request.Limit))
}

type filterShape struct {
	kind      string
	values    []*string
	hasValues bool
	rng       sq.SessionResultRange
}

func eventShapes(filters []sq.SessionEventMetadataFilter) []filterShape {
	out := make([]filterShape, len(filters))
	for i, filter := range filters {
		values := make([]*string, len(filter.Values))
		for j := range filter.Values {
			values[j] = &filter.Values[j]
		}
		out[i] = filterShape{kind: filter.Kind, values: values, hasValues: filter.Values != nil, rng: filter.SessionResultRange}
	}
	return out
}

func canonicalFilters(filters []filterShape) []json.RawMessage {
	encoded := make([]string, len(filters))
	for i, filter := range filters {
		if filter.hasValues {
			values := slices.Clone(filter.values)
			slices.SortStableFunc(values, compareNullable)
			plain := make([]any, len(values))
			for j, value := range values {
				if value != nil {
					plain[j] = *value
				}
			}
			encoded[i] = jsJSON(object("kind", filter.kind, "values", plain))
			continue
		}
		var from, to any
		if filter.rng.From != nil {
			from = *filter.rng.From
		}
		if filter.rng.To != nil {
			to = *filter.rng.To
		}
		encoded[i] = jsJSON(object("kind", filter.kind, "from", from, "to", to))
	}
	slices.SortStableFunc(encoded, localeCompare)
	out := make([]json.RawMessage, len(encoded))
	for i, text := range encoded {
		out[i] = json.RawMessage(text)
	}
	return out
}

func compareNullable(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return localeCompare(*a, *b)
}

func isJSWhitespace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

// MakeSnippet builds a whitespace-normalized excerpt of at most maxChars
// Unicode code points, positioned around the first FTS5 highlight marker.
func MakeSnippet(markedText string, maxChars int) string {
	clean, matchStart := normalizeMarkedText(markedText)
	characters := []rune(clean)
	if len(characters) <= maxChars {
		return clean
	}
	if maxChars == 1 {
		return "…"
	}
	matchedIndex := min(matchStart, len(characters)-1)
	start := max(0, matchedIndex-maxChars/3)
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	suffix := "…"
	// Lengths are UTF-16 code units in DSH; "…" is one unit.
	unitLen := func(text string) int { return utf8.RuneCountInString(text) }
	contentLength := maxChars - unitLen(prefix) - unitLen(suffix)
	if contentLength < 1 {
		start = matchedIndex
		suffix = ""
		contentLength = maxChars - unitLen(prefix) - unitLen(suffix)
	} else if matchedIndex >= start+contentLength {
		start = matchedIndex - contentLength + 1
	}
	end := min(len(characters), start+contentLength)
	if end == len(characters) {
		suffix = ""
		contentLength = maxChars - unitLen(prefix)
		start = max(0, end-contentLength)
	}
	end = min(len(characters), start+contentLength)
	return prefix + string(characters[start:end]) + suffix
}

func normalizeMarkedText(markedText string) (string, int) {
	characters := []rune{}
	matchStart := -1
	for _, character := range markedText {
		switch {
		case string(character) == FtsHighlightStart:
			if matchStart < 0 {
				matchStart = len(characters)
			}
		case string(character) == FtsHighlightEnd:
		case isJSWhitespace(character):
			if len(characters) > 0 && characters[len(characters)-1] != ' ' {
				characters = append(characters, ' ')
			}
		default:
			characters = append(characters, character)
		}
	}
	if n := len(characters); n > 0 && characters[n-1] == ' ' {
		characters = characters[:n-1]
	}
	if matchStart < 0 {
		matchStart = 0
	}
	return string(characters), matchStart
}

func collapseWhitespace(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if isJSWhitespace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeQuery(value string) (string, error) {
	query := collapseWhitespace(value)
	if query == "" {
		return "", sq.NewSessionQueryError("session-search query must contain non-whitespace text", sq.CodeInvalidQuery, nil)
	}
	if strings.Contains(query, "\x00") {
		return "", sq.NewSessionQueryError("session-search query must not contain NUL", sq.CodeInvalidQuery, nil)
	}
	return SanitizeFtsText(query), nil
}

func materializeMetadataFilters(filters []sq.SessionEventMetadataFilter) ([]sq.SessionEventMetadataFilter, error) {
	for _, filter := range filters {
		switch filter.Kind {
		case sq.FilterSeq, sq.FilterTime, sq.FilterType, sq.FilterSurface:
		case sq.FilterText:
			return nil, sq.NewSessionQueryError("session-search metadata filters do not accept text clauses", sq.CodeInvalidFilter, nil)
		default:
			return nil, unknownFilter(filter.Kind)
		}
	}
	return sq.MaterializeSessionEventResultFilters(filters)
}

func normalizeLimit(value *int, limits QueryLimits) (int, error) {
	limit := limits.DefaultLimit
	if value != nil {
		limit = *value
	}
	maxLimit := min(limits.MaxLimit, SqliteMaxPageLimit)
	if limit < 1 || limit > maxLimit {
		return 0, sq.NewSessionQueryError(fmt.Sprintf("session-search limit must be an integer between 1 and %d", maxLimit), sq.CodeInvalidLimit, nil)
	}
	return limit, nil
}

func derefStrings(values []*string) []string {
	out := []string{}
	for _, value := range values {
		if value != nil {
			out = append(out, *value)
		}
	}
	return out
}

func addList(clauses []string, params []any, column string, values []string) ([]string, []any, error) {
	if len(values) == 0 {
		return append(clauses, "0"), params, nil
	}
	placeholders, params, err := appendListBindings(params, values)
	if err != nil {
		return nil, nil, err
	}
	return append(clauses, column+" IN ("+placeholders+")"), params, nil
}

func addNullableList(clauses []string, params []any, column string, values []*string) ([]string, []any, error) {
	if len(values) == 0 {
		return append(clauses, "0"), params, nil
	}
	concrete := derefStrings(values)
	parts := []string{}
	if len(concrete) > 0 {
		placeholders, next, err := appendListBindings(params, concrete)
		if err != nil {
			return nil, nil, err
		}
		params = next
		parts = append(parts, column+" IN ("+placeholders+")")
	}
	if slices.Contains(values, nil) {
		parts = append(parts, column+" IS NULL")
	}
	return append(clauses, "("+strings.Join(parts, " OR ")+")"), params, nil
}

func addRange(clauses []string, params []any, column string, r sq.SessionResultRange) ([]string, []any, error) {
	if r.From != nil {
		if err := AssertPortableBindingCount(len(params) + 1); err != nil {
			return nil, nil, err
		}
		clauses = append(clauses, "CAST("+column+" AS INTEGER) >= ?")
		params = append(params, *r.From)
	}
	if r.To != nil {
		if err := AssertPortableBindingCount(len(params) + 1); err != nil {
			return nil, nil, err
		}
		clauses = append(clauses, "CAST("+column+" AS INTEGER) <= ?")
		params = append(params, *r.To)
	}
	return clauses, params, nil
}

func appendListBindings(params []any, values []string) (string, []any, error) {
	if err := AssertPortableBindingCount(len(params) + len(values)); err != nil {
		return "", nil, err
	}
	marks := make([]string, len(values))
	for i, value := range values {
		params = append(params, value)
		marks[i] = "?"
	}
	return strings.Join(marks, ", "), params, nil
}

func unknownFilter(kind string) error {
	if kind == "" {
		return sq.NewSessionQueryError("session filter contains unknown kind (missing)", sq.CodeInvalidFilter, nil)
	}
	return sq.NewSessionQueryError(fmt.Sprintf("session filter contains unknown kind \"%s\"", kind), sq.CodeInvalidFilter, nil)
}
