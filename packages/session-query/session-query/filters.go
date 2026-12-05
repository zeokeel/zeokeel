// Port of DSH packages/session-query/session-query/src/filters.ts: pure
// provider-independent predicates for logical sessions and event text.

package sessionquery

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
)

// FilterSessionResults applies ANDed logical-session filters while
// preserving input order.
func FilterSessionResults(records []SessionRecord, filters []SessionResultFilter) ([]SessionRecord, error) {
	predicates := make([]func(SessionRecord) bool, 0, len(filters))
	for _, filter := range filters {
		predicate, err := sessionPredicate(filter)
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}
	out := []SessionRecord{}
	for _, record := range records {
		if every(predicates, record) {
			out = append(out, record)
		}
	}
	return out, nil
}

// FilterSessionEventDocuments applies ANDed event filters to extracted
// semantic documents, in input order.
func FilterSessionEventDocuments(documents []SessionEventSearchDocument, filters []SessionEventResultFilter) ([]SessionEventSearchDocument, error) {
	predicates := make([]func(SessionEventSearchDocument) bool, 0, len(filters))
	for _, filter := range filters {
		predicate, err := eventPredicate(filter)
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}
	out := []SessionEventSearchDocument{}
	for _, document := range documents {
		if every(predicates, document) {
			out = append(out, document)
		}
	}
	return out, nil
}

func every[T any](predicates []func(T) bool, value T) bool {
	for _, predicate := range predicates {
		if !predicate(value) {
			return false
		}
	}
	return true
}

// MaterializeSessionResultFilters copies and validates logical-session
// filters before an asynchronous boundary.
func MaterializeSessionResultFilters(filters []SessionResultFilter) ([]SessionResultFilter, error) {
	out := make([]SessionResultFilter, 0, len(filters))
	for _, filter := range filters {
		switch filter.Kind {
		case FilterID:
			values, err := copyStrings(filter.Kind, filter.Values)
			if err != nil {
				return nil, err
			}
			out = append(out, SessionResultFilter{Kind: filter.Kind, Values: values})
		case FilterCwd, FilterParent:
			values, err := copyNullableStrings(filter.Kind, filter.Values)
			if err != nil {
				return nil, err
			}
			out = append(out, SessionResultFilter{Kind: filter.Kind, Values: values})
		case FilterCreatedAt:
			copied, err := copyRange(filter.Kind, filter.SessionResultRange)
			if err != nil {
				return nil, err
			}
			out = append(out, SessionResultFilter{Kind: filter.Kind, SessionResultRange: copied})
		case FilterAvailability:
			values, err := copyStrings(filter.Kind, filter.Values)
			if err != nil {
				return nil, err
			}
			if err := assertAllowedValues(filter.Kind, derefAll(values), []string{"live", "persisted"}); err != nil {
				return nil, err
			}
			out = append(out, SessionResultFilter{Kind: filter.Kind, Values: values})
		default:
			return nil, unknownFilter(filter.Kind)
		}
	}
	return out, nil
}

// MaterializeSessionEventResultFilters copies and validates event filters
// before an asynchronous boundary.
func MaterializeSessionEventResultFilters(filters []SessionEventResultFilter) ([]SessionEventResultFilter, error) {
	out := make([]SessionEventResultFilter, 0, len(filters))
	for _, filter := range filters {
		switch filter.Kind {
		case FilterSeq, FilterTime:
			copied, err := copyRange(filter.Kind, filter.SessionResultRange)
			if err != nil {
				return nil, err
			}
			out = append(out, SessionEventResultFilter{Kind: filter.Kind, SessionResultRange: copied})
		case FilterType:
			if filter.Values == nil {
				return nil, invalidFilter(filter.Kind + " filter values must be an array of strings")
			}
			out = append(out, SessionEventResultFilter{Kind: filter.Kind, Values: slices.Clone(filter.Values)})
		case FilterSurface:
			if filter.Values == nil {
				return nil, invalidFilter(filter.Kind + " filter values must be an array of strings")
			}
			if err := assertAllowedValues(filter.Kind, filter.Values, []string{SurfaceCurrent, SurfaceShadowed, SurfaceLogOnly}); err != nil {
				return nil, err
			}
			out = append(out, SessionEventResultFilter{Kind: filter.Kind, Values: slices.Clone(filter.Values)})
		case FilterText:
			if filter.Text == nil {
				return nil, invalidFilter("text filter text must be a string")
			}
			text := *filter.Text
			out = append(out, SessionEventResultFilter{Kind: filter.Kind, Text: &text})
		default:
			return nil, unknownFilter(filter.Kind)
		}
	}
	return out, nil
}

// jsWhitespaceClass is JavaScript's Unicode `\s` as an RE2 class.
const jsWhitespaceClass = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// CompileSessionTextFilter compiles a literal case-insensitive,
// whitespace-flexible semantic-text match, safe from regex injection.
func CompileSessionTextFilter(text string) (*regexp.Regexp, error) {
	trimmed := jsTrim(text)
	if trimmed == "" {
		return nil, NewSessionQueryError("session text filter must contain non-whitespace text", CodeInvalidFilter, nil)
	}
	parts := strings.FieldsFunc(trimmed, isJSWhitespace)
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}
	return regexp.MustCompile(`(?i)` + strings.Join(parts, jsWhitespaceClass+`+`)), nil
}

func nullable(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func containsNullable(values []*string, value *string) bool {
	for _, candidate := range values {
		if (candidate == nil) == (value == nil) && (candidate == nil || *candidate == *value) {
			return true
		}
	}
	return false
}

func sessionPredicate(filter SessionResultFilter) (func(SessionRecord) bool, error) {
	switch filter.Kind {
	case FilterID:
		return func(record SessionRecord) bool {
			return containsNullable(filter.Values, nullable(string(record.Header.ID)))
		}, nil
	case FilterCwd:
		return func(record SessionRecord) bool { return containsNullable(filter.Values, nullable(record.Header.Cwd)) }, nil
	case FilterCreatedAt:
		if err := validateRange(filter.Kind, filter.SessionResultRange); err != nil {
			return nil, err
		}
		return func(record SessionRecord) bool {
			return matchesRange(float64(record.Header.CreatedAt), filter.SessionResultRange)
		}, nil
	case FilterParent:
		return func(record SessionRecord) bool {
			return containsNullable(filter.Values, nullable(string(record.Header.ParentSession)))
		}, nil
	case FilterAvailability:
		values := []string{}
		for _, value := range filter.Values {
			if value != nil {
				values = append(values, *value)
			}
		}
		if err := assertAllowedValues(filter.Kind, values, []string{"live", "persisted"}); err != nil {
			return nil, err
		}
		return func(record SessionRecord) bool {
			for _, value := range values {
				if (value == "live" && record.Live) || (value == "persisted" && record.Persisted) {
					return true
				}
			}
			return false
		}, nil
	}
	return nil, unknownFilter(filter.Kind)
}

func eventPredicate(filter SessionEventResultFilter) (func(SessionEventSearchDocument) bool, error) {
	switch filter.Kind {
	case FilterSeq, FilterTime:
		if err := validateRange(filter.Kind, filter.SessionResultRange); err != nil {
			return nil, err
		}
		seq := filter.Kind == FilterSeq
		return func(document SessionEventSearchDocument) bool {
			value := float64(document.Time)
			if seq {
				value = float64(document.Seq)
			}
			return matchesRange(value, filter.SessionResultRange)
		}, nil
	case FilterType:
		return func(document SessionEventSearchDocument) bool { return slices.Contains(filter.Values, document.Type) }, nil
	case FilterSurface:
		if err := assertAllowedValues(filter.Kind, filter.Values, []string{SurfaceCurrent, SurfaceShadowed, SurfaceLogOnly}); err != nil {
			return nil, err
		}
		return func(document SessionEventSearchDocument) bool {
			return slices.Contains(filter.Values, document.Surface)
		}, nil
	case FilterText:
		text := ""
		if filter.Text != nil {
			text = *filter.Text
		}
		pattern, err := CompileSessionTextFilter(text)
		if err != nil {
			return nil, err
		}
		return func(document SessionEventSearchDocument) bool { return pattern.MatchString(document.Text) }, nil
	}
	return nil, unknownFilter(filter.Kind)
}

func copyStrings(name string, values []*string) ([]*string, error) {
	if values == nil || slices.Contains(values, nil) {
		return nil, invalidFilter(name + " filter values must be an array of strings")
	}
	return copyValues(values), nil
}

func copyNullableStrings(name string, values []*string) ([]*string, error) {
	if values == nil {
		return nil, invalidFilter(name + " filter values must be an array of strings or null")
	}
	return copyValues(values), nil
}

func derefAll(values []*string) []string {
	out := []string{}
	for _, value := range values {
		if value != nil {
			out = append(out, *value)
		}
	}
	return out
}

func copyValues(values []*string) []*string {
	out := make([]*string, len(values))
	for i, value := range values {
		if value != nil {
			copied := *value
			out[i] = &copied
		}
	}
	return out
}

func copyRange(kind string, r SessionResultRange) (SessionResultRange, error) {
	var out SessionResultRange
	if r.From != nil {
		from := *r.From
		out.From = &from
	}
	if r.To != nil {
		to := *r.To
		out.To = &to
	}
	return out, validateRange(kind, out)
}

func unknownFilter(kind string) error {
	if kind == "" {
		return invalidFilter("unknown filter kind (missing)")
	}
	return invalidFilter(fmt.Sprintf("unknown filter kind %q", kind))
}

func assertAllowedValues(name string, values []string, allowed []string) error {
	for _, value := range values {
		if !slices.Contains(allowed, value) {
			return NewSessionQueryError(fmt.Sprintf("session %s filter contains unknown value %q", name, value), CodeInvalidFilter, nil)
		}
	}
	return nil
}

func isFinite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func validateRange(name string, r SessionResultRange) error {
	if r.From != nil && !isFinite(*r.From) {
		return invalidFilter(name + " filter from must be finite")
	}
	if r.To != nil && !isFinite(*r.To) {
		return invalidFilter(name + " filter to must be finite")
	}
	if r.From != nil && r.To != nil && *r.From > *r.To {
		return invalidFilter(name + " filter from must be less than or equal to to")
	}
	return nil
}

func matchesRange(value float64, r SessionResultRange) bool {
	return (r.From == nil || value >= *r.From) && (r.To == nil || value <= *r.To)
}

func invalidFilter(detail string) error {
	return NewSessionQueryError("session "+detail, CodeInvalidFilter, nil)
}
