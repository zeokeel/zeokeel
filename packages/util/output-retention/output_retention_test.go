// Port of DSH packages/util/output-retention/tests/output-retention.spec.ts.

package outputretention

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func items[T any](t *testing.T, max int) *ItemRetainer[T] {
	t.Helper()
	r, err := NewItemRetainer[T](ItemRetentionStrategy{Kind: "head", MaxItems: max})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func text(t *testing.T, s TextRetentionStrategy) *TextRetainer {
	t.Helper()
	r, err := NewTextRetainer(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func head(n int) TextRetentionStrategy { return TextRetentionStrategy{Kind: TextHead, MaxBytes: n} }
func tail(n int) TextRetentionStrategy { return TextRetentionStrategy{Kind: TextTail, MaxBytes: n} }
func headTail(h, t int) TextRetentionStrategy {
	return TextRetentionStrategy{Kind: TextHeadTail, HeadBytes: h, TailBytes: t}
}

var (
	kept      = PushDecision{Kept: true, Truncated: false}
	dropped   = PushDecision{Kept: false, Truncated: true}
	none      = Omitted{Kind: OmittedNone}
	exact     = func(n int) Omitted { return Omitted{Kind: OmittedExact, Count: n} }
	replaceCh = "�"
)

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

// ItemRetainer — head retention

func TestItemRetainerKeepsFirstMaxItemsWithExactOmittedCount(t *testing.T) {
	r := items[string](t, 2)
	eq(t, r.Push("a"), kept)
	eq(t, r.Push("b"), kept)
	eq(t, r.Push("c"), dropped)
	result := r.Finish()
	eq(t, result.Items, []string{"a", "b"})
	eq(t, result.Kept, 2)
	eq(t, result.Seen, 3)
	eq(t, result.Truncated, true)
	eq(t, result.Omitted, exact(1))
}

func TestItemRetainerReportsNoneWhenEverythingFits(t *testing.T) {
	r := items[int](t, 3)
	r.Push(1)
	r.Push(2)
	result := r.Finish()
	eq(t, result.Items, []int{1, 2})
	eq(t, result.Truncated, false)
	eq(t, result.Omitted, none)
}

func TestItemRetainerKeepsDrainingPastTheCap(t *testing.T) {
	r := items[string](t, 1)
	eq(t, r.Push("a"), kept)
	eq(t, r.Push("b"), dropped)
	eq(t, r.Push("c"), dropped)
	result := r.Finish()
	eq(t, result.Items, []string{"a"})
	eq(t, result.Seen, 3)
	eq(t, result.Omitted, exact(2))
}

func TestItemRetainerZeroBudget(t *testing.T) {
	r := items[string](t, 0)
	eq(t, r.Push("a"), dropped)
	result := r.Finish()
	eq(t, result.Items, []string{})
	eq(t, result.Kept, 0)
	eq(t, result.Omitted, exact(1))
}

func TestItemRetainerRejectsNegativeMaxItems(t *testing.T) {
	_, err := NewItemRetainer[string](ItemRetentionStrategy{Kind: "head", MaxItems: -1})
	if err == nil || err.Error() != "maxItems must be a non-negative integer" {
		t.Fatalf("err = %v", err)
	}
}

// TextRetainer — head

func TestTextHeadKeepsPrefixAndCountsOmittedBytes(t *testing.T) {
	r := text(t, head(5))
	eq(t, r.PushString("abc"), kept)
	eq(t, r.PushString("de"), kept)
	eq(t, r.PushString("fgh"), dropped)
	result := r.Finish()
	eq(t, result.Text, "abcde")
	eq(t, result.Truncated, true)
	eq(t, result.OmittedBytes, exact(3))
}

func TestTextHeadFlagsPartiallyDroppedChunk(t *testing.T) {
	r := text(t, head(4))
	r.PushString("ab")
	eq(t, r.PushString("cde"), dropped)
	eq(t, r.Finish().Text, "abcd")
}

func TestTextHeadKeepsDrainingPastTheCap(t *testing.T) {
	r := text(t, head(3))
	r.PushString("abc")
	eq(t, r.PushString("defg"), dropped)
	result := r.Finish()
	eq(t, result.Text, "abc")
	eq(t, result.OmittedBytes, exact(4))
}

// TextRetainer — tail

func TestTextTailKeepsFinalBytes(t *testing.T) {
	r := text(t, tail(4))
	eq(t, r.PushString("hello"), dropped)
	r.PushString("world")
	result := r.Finish()
	eq(t, result.Text, "orld")
	eq(t, result.Truncated, true)
	eq(t, result.OmittedBytes, exact(6))
}

func TestTextTailKeepsEverythingUnderTheCap(t *testing.T) {
	r := text(t, tail(100))
	r.PushString("short")
	result := r.Finish()
	eq(t, result.Text, "short")
	eq(t, result.Truncated, false)
	eq(t, result.OmittedBytes, none)
}

func TestTextTailDropsOldChunks(t *testing.T) {
	r := text(t, tail(3))
	for _, c := range []string{"11", "22", "33", "44"} {
		r.PushString(c)
	}
	eq(t, r.Finish().Text, "344")
	if r.suffixHeld > 3 {
		t.Fatalf("suffix holds %d bytes", r.suffixHeld)
	}
}

// TextRetainer — headTail

func TestTextHeadTailOmitsTheMiddle(t *testing.T) {
	r := text(t, headTail(3, 3))
	r.PushString("abcdefghij")
	result := r.Finish()
	eq(t, result.Text, "abchij")
	eq(t, result.Truncated, true)
	eq(t, result.OmittedBytes, exact(4))
}

func TestTextHeadTailDoesNotDoubleCount(t *testing.T) {
	r := text(t, headTail(3, 3))
	r.PushString("abcdef")
	result := r.Finish()
	eq(t, result.Text, "abcdef")
	eq(t, result.Truncated, false)
	eq(t, result.OmittedBytes, none)
}

func TestTextHeadTailKeepsCodepointSpanningArtificialSplit(t *testing.T) {
	r := text(t, headTail(1, 3))
	r.PushString("éab")
	result := r.Finish()
	eq(t, result.Text, "éab")
	eq(t, result.Truncated, false)
	eq(t, result.OmittedBytes, none)
}

func TestTextHeadTailTrimsBoundaryPartialsOnRealGap(t *testing.T) {
	r := text(t, headTail(2, 2))
	r.PushString("a€€b")
	result := r.Finish()
	eq(t, result.Truncated, true)
	if strings.Contains(result.Text, replaceCh) || !strings.HasPrefix(result.Text, "a") || !strings.HasSuffix(result.Text, "b") {
		t.Fatalf("text = %q", result.Text)
	}
}

// TextRetainer — zero budgets

func TestTextHeadZeroKeepsNothing(t *testing.T) {
	r := text(t, head(0))
	eq(t, r.PushString("x"), dropped)
	result := r.Finish()
	eq(t, result.Text, "")
	eq(t, result.OmittedBytes, exact(1))
}

func TestTextEmptyStreamOmitsNothing(t *testing.T) {
	result := text(t, headTail(2, 2)).Finish()
	eq(t, result.Text, "")
	eq(t, result.Truncated, false)
	eq(t, result.OmittedBytes, none)
}

func TestTextRejectsNegativeBudgets(t *testing.T) {
	for _, c := range []struct {
		s    TextRetentionStrategy
		want string
	}{
		{head(-1), "maxBytes must be a non-negative integer"},
		{tail(-2), "maxBytes must be a non-negative integer"},
		{headTail(-1, 2), "headBytes must be a non-negative integer"},
		{headTail(2, -1), "tailBytes must be a non-negative integer"},
	} {
		_, err := NewTextRetainer(c.s)
		if err == nil || err.Error() != c.want {
			t.Fatalf("%+v: err = %v", c.s, err)
		}
	}
}

// TextRetainer — UTF-8 boundary handling

func TestTextTrimsPartialCodepointAtHeadCut(t *testing.T) {
	r := text(t, head(2))
	r.PushString("a€b")
	result := r.Finish()
	eq(t, result.Text, "a")
	eq(t, result.OmittedBytes, exact(4))
}

func TestTextTrimsLeadingPartialCodepointAtTailCut(t *testing.T) {
	r := text(t, tail(2))
	r.PushString("a€b")
	result := r.Finish()
	eq(t, result.Text, "b")
	eq(t, result.OmittedBytes, exact(4))
}

func TestTextOmittedCountMatchesBytesAbsentAcrossHeadTailTrim(t *testing.T) {
	r := text(t, headTail(2, 2))
	r.PushString("a€€b")
	result := r.Finish()
	eq(t, result.OmittedBytes, exact(8-len(result.Text)))
}

func TestTextPreservesWholeCodepointThatFits(t *testing.T) {
	r := text(t, head(3))
	r.PushString("€x")
	eq(t, r.Finish().Text, "€")
}

func TestTextDoesNotReconstructCodepointAcrossGap(t *testing.T) {
	r := text(t, headTail(2, 2))
	r.PushString("€€€")
	result := r.Finish()
	if strings.Contains(result.Text, replaceCh) || !result.Truncated {
		t.Fatalf("result = %#v", result)
	}
}

func TestTextAcceptsRawByteChunks(t *testing.T) {
	r := text(t, head(2))
	r.Push([]byte("xy"))
	r.Push([]byte("z"))
	eq(t, r.Finish().Text, "xy")
}

func TestTextTrimsPartialTwoByteCodepoint(t *testing.T) {
	r := text(t, head(2))
	r.PushString("aé")
	eq(t, r.Finish().Text, "a")
}

func TestTextTrimsPartialFourByteCodepoint(t *testing.T) {
	r := text(t, head(3))
	r.PushString("a😀")
	eq(t, r.Finish().Text, "a")
}

func TestTextKeepsWholeFourByteCodepoint(t *testing.T) {
	r := text(t, head(4))
	r.PushString("😀x")
	eq(t, r.Finish().Text, "😀")
}

func TestTextLeavesStrayContinuationRunUntouched(t *testing.T) {
	r := text(t, head(2))
	r.Push([]byte{0x80, 0x80, 0x7a})
	result := r.Finish()
	eq(t, result.OmittedBytes, exact(1))
	eq(t, result.Text, replaceCh+replaceCh)
}

func TestTextLeavesInvalidLeadByteUntouched(t *testing.T) {
	r := text(t, head(1))
	r.Push([]byte{0xf8, 0x61})
	eq(t, r.Finish().OmittedBytes, exact(1))
}

// The decoder replaces maximal ill-formed subparts like WHATWG TextDecoder.
func TestDecodeUTF8MatchesTextDecoder(t *testing.T) {
	for _, c := range []struct {
		in   []byte
		want string
	}{
		{[]byte{0xef, 0xbb, 0xbf, 'a'}, "a"},
		{[]byte{0xe2, 0x82, 'a'}, replaceCh + "a"},
		{[]byte{0xe2, 0x82}, replaceCh},
		{[]byte{0xed, 0xa0, 0x80}, replaceCh + replaceCh + replaceCh},
		{[]byte{0xf0, 0x9f, 0x98}, replaceCh},
		{[]byte{0xc0, 0xaf}, replaceCh + replaceCh},
	} {
		eq(t, decodeUTF8(c.in), c.want)
	}
}

// describeOmitted — false precision safety

func TestDescribeOmitted(t *testing.T) {
	eq(t, DescribeOmitted(exact(3), UnitItems), "Omitted 3 items.")
	eq(t, DescribeOmitted(exact(12), UnitBytes), "Omitted 12 bytes.")
	eq(t, DescribeOmitted(Omitted{Kind: OmittedUnknown}, UnitLines), "More lines were omitted.")
	eq(t, DescribeOmitted(none, UnitChars), "")
}

// formatRetentionNotice

func notice(omitted Omitted) RetentionNotice {
	return RetentionNotice{Scope: "grep", Strategy: "head", Unit: UnitItems, Limit: RetentionLimit{Count: 100}, Kept: 100, Omitted: omitted}
}

func TestFormatRetentionNoticeJoinsClauseAndRecovery(t *testing.T) {
	out := FormatRetentionNotice(notice(exact(25)), func(n RetentionNotice) string {
		return fmt.Sprintf("Results capped at %d. Narrow the pattern, path, or include to see more.", n.Kept)
	})
	eq(t, out, "Omitted 25 items. Results capped at 100. Narrow the pattern, path, or include to see more.")
}

func TestFormatRetentionNoticeOmitsEmptyHalves(t *testing.T) {
	eq(t, FormatRetentionNotice(notice(none), func(RetentionNotice) string { return "Recovery text." }), "Recovery text.")
	eq(t, FormatRetentionNotice(notice(exact(2)), func(RetentionNotice) string { return "" }), "Omitted 2 items.")
}

func TestFormatRetentionNoticePassesHeadTailLimit(t *testing.T) {
	n := RetentionNotice{Scope: "bash stdout", Strategy: "headTail", Unit: UnitBytes,
		Limit: RetentionLimit{HeadTail: &HeadTailLimit{Head: 2000, Tail: 2000}}, Kept: 4000, Omitted: exact(500)}
	out := FormatRetentionNotice(n, func(n RetentionNotice) string {
		if n.Limit.HeadTail == nil {
			return ""
		}
		return fmt.Sprintf("Kept %dB head + %dB tail.", n.Limit.HeadTail.Head, n.Limit.HeadTail.Tail)
	})
	eq(t, out, "Omitted 500 bytes. Kept 2000B head + 2000B tail.")
}

func TestJSONShapes(t *testing.T) {
	data, err := json.Marshal(notice(exact(2)))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, string(data), `{"scope":"grep","strategy":"head","unit":"items","limit":100,"kept":100,"omitted":{"kind":"exact","count":2}}`)
	data, _ = json.Marshal(RetainedText{Text: "x", OmittedBytes: none})
	eq(t, string(data), `{"text":"x","truncated":false,"omittedBytes":{"kind":"none"}}`)
	data, _ = json.Marshal(RetentionLimit{HeadTail: &HeadTailLimit{Head: 1, Tail: 2}})
	eq(t, string(data), `{"head":1,"tail":2}`)
	var o Omitted
	if err := json.Unmarshal([]byte(`{"kind":"exact","count":7}`), &o); err != nil {
		t.Fatal(err)
	}
	eq(t, o, exact(7))
}

// truncateWithoutSplittingSurrogatePair

func TestTruncateCapsAtMaxChars(t *testing.T) {
	eq(t, TruncateWithoutSplittingSurrogatePair("abcdef", 3), "abc")
	eq(t, TruncateWithoutSplittingSurrogatePair("abcdef", 0), "")
	eq(t, TruncateWithoutSplittingSurrogatePair("abcdef", 1), "a")
}

func TestTruncateReturnsTextWithinCapUnchanged(t *testing.T) {
	eq(t, TruncateWithoutSplittingSurrogatePair("abc", 3), "abc")
	eq(t, TruncateWithoutSplittingSurrogatePair("abc", 9), "abc")
	eq(t, TruncateWithoutSplittingSurrogatePair("", 0), "")
}

func TestTruncateDropsUnpairedHalf(t *testing.T) {
	eq(t, TruncateWithoutSplittingSurrogatePair("ab😀cd", 3), "ab")
	eq(t, TruncateWithoutSplittingSurrogatePair("ab😀cd", 4), "ab😀")
	eq(t, TruncateWithoutSplittingSurrogatePair("😀😀", 1), "")
	eq(t, TruncateWithoutSplittingSurrogatePair("😀😀", 3), "😀")
}

func TestTruncateNeverSplitsAPairAtAnyCap(t *testing.T) {
	text := "a😀b😀c"
	length := len(utf16.Encode([]rune(text)))
	for maxChars := 0; maxChars <= length; maxChars++ {
		capped := TruncateWithoutSplittingSurrogatePair(text, maxChars)
		if n := len(utf16.Encode([]rune(capped))); n > maxChars {
			t.Fatalf("cap %d: %d units", maxChars, n)
		}
		if !strings.HasPrefix(text, capped) {
			t.Fatalf("cap %d: %q is not a prefix", maxChars, capped)
		}
	}
}
