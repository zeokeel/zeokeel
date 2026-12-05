// Shared test helpers for the DSH packages/util/time spec ports.

package time

import (
	"testing"
	stdtime "time"
)

// ms is Date.parse for the ISO spellings the DSH specs use.
func ms(t *testing.T, value string) int64 {
	t.Helper()
	parsed, err := stdtime.Parse(stdtime.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("fixture instant %q: %v", value, err)
	}
	return parsed.UnixMilli()
}

type nexter interface {
	Next(after int64) (string, bool, error)
}

func next(t *testing.T, rule nexter, after int64) string {
	t.Helper()
	value, ok, err := rule.Next(after)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return value
}

func eq[T comparable](t *testing.T, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}
