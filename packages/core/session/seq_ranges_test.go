// Port of DSH packages/core/session/tests/seq-ranges.spec.ts.

package session

import (
	"reflect"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func seqsOf(values ...int) []SessionSeq {
	out := make([]SessionSeq, len(values))
	for i, v := range values {
		out[i] = SessionSeq(v)
	}
	return out
}

func TestSeqRangesRoundTrip(t *testing.T) {
	for _, values := range [][]int{{}, {5}, {10, 11, 12, 13, 14}, {16, 17, 100, 200, 201, 202, 203}, {3, 2}, {MaxSafeInteger - 1, 0, MaxSafeInteger - 2}} {
		encoded := EncodeSeqRanges(seqsOf(values...))
		decoded, err := DecodeSeqRanges(jv(t, sf.Stringify(encoded)), MaxSafeInteger)
		mustOK(t, err)
		if !reflect.DeepEqual(decoded, seqsOf(values...)) {
			t.Fatalf("%v -> %v", values, decoded)
		}
	}
}

func TestSeqRangesEncodesOnlyProfitableIncreasingRuns(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want string
	}{{[]int{1, 3, 4, 5, 7}, `[1,[3,5],7]`}, {[]int{1, 3, 4, 7}, `[1,3,4,7]`}, {[]int{3, 2}, `[3,2]`}} {
		if got := sf.Stringify(EncodeSeqRanges(seqsOf(c.in...))); got != c.want {
			t.Fatalf("%v: %s", c.in, got)
		}
	}
}

func TestSeqRangesNoPersistenceOnlyLengthLimit(t *testing.T) {
	values := make([]SessionSeq, 1_000_001)
	for i := range values {
		values[i] = SessionSeq(i)
	}
	if got := sf.Stringify(EncodeSeqRanges(values)); got != `[[0,1000000]]` {
		t.Fatal(got)
	}
}

func TestSeqRangesRejectsMalformed(t *testing.T) {
	cases := []struct {
		js   string
		max  int
		want string
	}{
		{`"nope"`, MaxSafeInteger, "must be an array"},
		{`[-1]`, MaxSafeInteger, "non-negative safe integers"},
		{`[[1]]`, MaxSafeInteger, "[start, end] pairs"},
		{`[[4,2]]`, MaxSafeInteger, "start <= end"},
		{`[[2,5],[4,7]]`, MaxSafeInteger, "strictly increasing"},
		{`[0]`, 0, "exceeds its event sequence"},
		{`[[0,10]]`, 10, "exceeds its event sequence"},
	}
	for _, c := range cases {
		_, err := DecodeSeqRanges(jv(t, c.js), c.max)
		mustErr(t, err, c.want)
	}
}
