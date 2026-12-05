// Port of DSH packages/session/session-format/tests/filename.spec.ts.

package sessionformat

import (
	"math"
	"testing"
)

func TestCanonicalSessionLogFilenames(t *testing.T) {
	t.Run("names version zero without a generation component and later generations with .vN", func(t *testing.T) {
		for v, want := range map[int]string{0: "session.jsonl", 1: "session.v1.jsonl", 27: "session.v27.jsonl"} {
			if got, err := SessionFormatLogFilename(float64(v)); err != nil || got != want {
				t.Fatal(got, err)
			}
		}
		for _, invalid := range []float64{-1, math.Copysign(0, -1), 1.5, 9007199254740992} {
			_, err := SessionFormatLogFilename(invalid)
			expectErr(t, err, "non-negative safe integer")
		}
	})

	t.Run("parses only canonical raw generation names", func(t *testing.T) {
		for name, want := range map[string]int{"session.jsonl": 0, "session.v1.jsonl": 1, "session.v27.jsonl": 27} {
			if got, ok := ParseSessionFormatLogFilename(name); !ok || got != want {
				t.Fatal(name, got, ok)
			}
		}
		for _, name := range []string{
			"session.v9007199254740992.jsonl", "session.v0.jsonl", "session.v01.jsonl", "session.V1.jsonl",
			"session.v1.backup.jsonl", "session.migration.deadbeef.tmp.jsonl", "session.v1.jsonl.zstd", "session.1.jsonl",
		} {
			if _, ok := ParseSessionFormatLogFilename(name); ok {
				t.Fatal(name)
			}
		}
	})
}
