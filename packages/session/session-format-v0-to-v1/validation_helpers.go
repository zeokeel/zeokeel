// Port of DSH packages/session/session-format-v0-to-v1/src/validation-helpers.ts,
// plus the Go-only throw/catch helpers that keep the validators line-for-line
// with DSH (see PARITY.md).

package sessionformatv0tov1

import (
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// releasedV0Record requires one plain JSON object.
func releasedV0Record(value sf.Value, label string) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("%s must be a JSON object", label)
	}
	return o, nil
}

// assertReleasedV0Keys requires every named member and no member outside the optional list.
func assertReleasedV0Keys(record *sf.Object, required, optional []string, label string) error {
	allowed := map[string]bool{}
	for _, k := range required {
		allowed[k] = true
	}
	for _, k := range optional {
		allowed[k] = true
	}
	for _, key := range record.Keys() {
		if !allowed[key] {
			return sf.Errorf("%s has unexpected member %s", label, sf.Stringify(key))
		}
	}
	for _, key := range required {
		if !record.Has(key) {
			return sf.Errorf("%s lacks required member %s", label, sf.Stringify(key))
		}
	}
	return nil
}

// failure carries a thrown error through panic inside one validator call.
type failure struct{ err error }

func throw(err error) { panic(failure{err}) }

func throwf(format string, args ...any) { throw(sf.Errorf(format, args...)) }

// catch converts a thrown failure back into an error return.
func catch(errp *error) {
	if r := recover(); r != nil {
		if f, ok := r.(failure); ok {
			*errp = f.err
			return
		}
		panic(r)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		throw(err)
	}
	return v
}

func check(err error) {
	if err != nil {
		throw(err)
	}
}

func record(value sf.Value, label string) *sf.Object { return must(releasedV0Record(value, label)) }

func keys(record *sf.Object, required, optional []string, label string) {
	check(assertReleasedV0Keys(record, required, optional, label))
}

func undef(v sf.Value) bool { return sf.IsUndefined(v) }

func str(v sf.Value) (string, bool) { return sf.AsString(v) }

// jsString renders a scalar like JavaScript String(value).
func jsString(v sf.Value) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return sf.FormatNumber(x)
	case int:
		return sf.FormatNumber(float64(x))
	case nil:
		return "null"
	}
	if sf.IsUndefined(v) {
		return "undefined"
	}
	return "[object Object]"
}

func joinJS(values []sf.Value) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = jsString(v)
	}
	return strings.Join(parts, ", ")
}

func strs(values ...string) []sf.Value {
	out := make([]sf.Value, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
