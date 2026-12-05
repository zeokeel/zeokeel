// Go-only test helpers shared by the ported specs.

package sessionformatv1tov2

import (
	"regexp"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// j parses a JSON literal (the TypeScript object literals of the specs).
func j(s string) sf.Value {
	v, err := sf.ParseJSON([]byte(s))
	if err != nil {
		panic(err.Error() + ": " + s)
	}
	return v
}

func o(s string) *sf.Object { return j(s).(*sf.Object) }

func ev(typ string, seq, time int, data string) *sf.Object {
	return sf.NewObject("type", typ, "seq", seq, "time", time, "data", j(data))
}

func expectError(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error matching %q, got nil", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("expected error matching %q, got %q", pattern, err.Error())
	}
}

func expectNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// matchObject mirrors vitest toMatchObject: objects match recursively by subset,
// arrays element-wise with equal length.
func matchObject(actual, expected sf.Value) bool {
	switch e := expected.(type) {
	case *sf.Object:
		a, ok := sf.AsObject(actual)
		if !ok {
			return false
		}
		for _, k := range e.Keys() {
			if !a.Has(k) || !matchObject(a.At(k), e.At(k)) {
				return false
			}
		}
		return true
	case []sf.Value:
		a, ok := sf.AsArray(actual)
		if !ok || len(a) != len(e) {
			return false
		}
		for i := range e {
			if !matchObject(a[i], e[i]) {
				return false
			}
		}
		return true
	}
	return sf.DeepEqual(actual, expected)
}

func expectMatch(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !matchObject(actual, expected) {
		t.Fatalf("value does not match\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

func expectEqual(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !sf.DeepEqual(actual, expected) {
		t.Fatalf("value differs\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

func eventsValue(events []sf.Event) []sf.Value {
	out := make([]sf.Value, len(events))
	for i, e := range events {
		out[i] = e
	}
	return out
}

func artifactValue(a *sf.Artifact) *sf.Object {
	return sf.NewObject("header", a.Header, "inheritedEventCount", a.InheritedEventCount, "events", eventsValue(a.Events))
}
