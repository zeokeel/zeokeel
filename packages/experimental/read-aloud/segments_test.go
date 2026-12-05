// Port of DSH packages/experimental/read-aloud/tests/segments.spec.ts and
// frames.spec.ts: spoken-length estimate, the rules that close a segment, and
// frames of whole samples from a byte stream that splits anywhere.

package readaloud

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func slices16(text string, ranges []TextRange) []string {
	units := utf16.Encode([]rune(text))
	out := []string{}
	for _, r := range ranges {
		out = append(out, string(utf16.Decode(units[r.Start:r.End])))
	}
	return out
}

func expectRanges(t *testing.T, got []TextRange, want ...TextRange) {
	t.Helper()
	if want == nil {
		want = []TextRange{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestEstimatesLettersDigitsAndPausesByKind(t *testing.T) {
	for text, want := range map[string]float64{
		"你好。": 700, "abc": 210, "かな한글𠀀": 1000, "3.14": 600, "a,b": 140, "a, b.": 590, "甲、乙：丙，丁\n": 1550, "😀 — *": 0, "": 0,
	} {
		if got := SpeechEstimateMs(text); got != want {
			t.Fatalf("%q: %v, want %v", text, got, want)
		}
	}
}

func TestReturnsNoSegmentWithoutALetterOrDigitAndOneForAShortText(t *testing.T) {
	rule := SegmentRule{TargetMs: 1000, MaxCharacters: 100}
	expectRanges(t, SegmentSpeech("", rule))
	expectRanges(t, SegmentSpeech("……\n——", rule))
	expectRanges(t, SegmentSpeech("你好。再见。", rule), TextRange{0, 6})
}

func TestClosesASegmentAtTheFirstSentenceEndPastTheTarget(t *testing.T) {
	expectRanges(t, SegmentSpeech(strings.Repeat("甲乙。", 6), SegmentRule{1000, 100}), TextRange{0, 6}, TextRange{6, 12}, TextRange{12, 18})
}

func TestKeepsARemainderOfAtMostHalfTheTargetInTheSegmentBeforeIt(t *testing.T) {
	text := strings.Repeat("甲乙。", 3)
	expectRanges(t, SegmentSpeech(text, SegmentRule{1300, 100}), TextRange{0, 6}, TextRange{6, 9})
	expectRanges(t, SegmentSpeech(text, SegmentRule{1400, 100}), TextRange{0, 9})
}

func TestWaitsLongerAtAClauseMarkOrSpaceAndInsideARun(t *testing.T) {
	expectRanges(t, SegmentSpeech(strings.Repeat("甲乙，", 8), SegmentRule{1000, 100}), TextRange{0, 9}, TextRange{9, 18}, TextRange{18, 24})
	words := strings.Repeat("word ", 50)
	if got := slices16(words, SegmentSpeech(words, SegmentRule{3000, 1000})); !reflect.DeepEqual(got,
		[]string{strings.Repeat("word ", 20), strings.Repeat("word ", 20), strings.Repeat("word ", 10)}) {
		t.Fatal(got)
	}
	run := strings.Repeat("甲", 300)
	expectRanges(t, SegmentSpeech(run, SegmentRule{5000, 1000}), TextRange{0, 100}, TextRange{100, 200}, TextRange{200, 300})
	expectRanges(t, SegmentSpeech(run, SegmentRule{15_000, 1000}), TextRange{0, 200}, TextRange{200, 300})
}

func TestNeverExceedsTheProviderLimit(t *testing.T) {
	expectRanges(t, SegmentSpeech(strings.Repeat("甲乙。", 100), SegmentRule{1e9, 150}), TextRange{0, 150}, TextRange{150, 300})
	expectRanges(t, SegmentSpeech(strings.Repeat("甲", 25), SegmentRule{1e9, 10}), TextRange{0, 10}, TextRange{10, 20}, TextRange{20, 25})
}

func TestLeavesTextWithoutALetterOrDigitOutOfEverySegment(t *testing.T) {
	text := "——\n甲乙。\n***\n丙丁。\n……"
	if got := slices16(text, SegmentSpeech(text, SegmentRule{100, 100})); !reflect.DeepEqual(got, []string{"甲乙。", "丙丁。"}) {
		t.Fatal(got)
	}
	if got := slices16(text, SegmentSpeech(text, SegmentRule{1e9, 100})); !reflect.DeepEqual(got, []string{"甲乙。\n***\n丙丁。"}) {
		t.Fatal(got)
	}
}

func TestCutsARunBeforeASurrogatePairInsteadOfThroughIt(t *testing.T) {
	text := "a" + strings.Repeat("𠀀", 60)
	ranges := SegmentSpeech(text, SegmentRule{1000, 1000})
	if len(ranges) != 2 || ranges[0].End-ranges[0].Start != 99 || ranges[1].End-ranges[1].Start != 22 {
		t.Fatal(ranges)
	}
	units := utf16.Encode([]rune(text))
	for _, r := range ranges {
		if utf16.IsSurrogate(rune(units[r.End-1])) && units[r.End-1] < 0xDC00 {
			t.Fatalf("segment %v ends inside a surrogate pair", r)
		}
	}
	// A limit too small to hold the pair leaves halves that are no letter.
	expectRanges(t, SegmentSpeech("𠀀", SegmentRule{1000, 1}))
}

func frames(t *testing.T, chunks [][]byte, frameBytes int) [][]byte {
	t.Helper()
	out := [][]byte{}
	index := 0
	err := PCMFrames(func() ([]byte, bool, error) {
		if index == len(chunks) {
			return nil, true, nil
		}
		index++
		return chunks[index-1], false, nil
	}, frameBytes, func(frame []byte) error {
		out = append(out, append([]byte(nil), frame...))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEmitsFullFramesAcrossChunkBordersAndThenTheRemainingWholeSamples(t *testing.T) {
	if got := frames(t, [][]byte{{1, 2, 3}, {4, 5, 6, 7}, {8, 9, 10}}, 4); !reflect.DeepEqual(got, [][]byte{{1, 2, 3, 4}, {5, 6, 7, 8}, {9, 10}}) {
		t.Fatal(got)
	}
	if got := frames(t, [][]byte{{1, 2, 3, 4, 5, 6, 7, 8}}, 4); !reflect.DeepEqual(got, [][]byte{{1, 2, 3, 4}, {5, 6, 7, 8}}) {
		t.Fatal(got)
	}
}

func TestDropsAFinalOddByteAndEmitsNothingForAnEmptyStream(t *testing.T) {
	if got := frames(t, [][]byte{{1, 2, 3}, {4, 5}}, 4); !reflect.DeepEqual(got, [][]byte{{1, 2, 3, 4}}) {
		t.Fatal(got)
	}
	if got := frames(t, [][]byte{{1}}, 4); len(got) != 0 {
		t.Fatal(got)
	}
	if got := frames(t, nil, 4); len(got) != 0 {
		t.Fatal(got)
	}
}
