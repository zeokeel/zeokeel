// Port of DSH packages/spill/spill-policy/tests/notice.spec.ts.

package spillpolicy

import (
	"strings"
	"testing"

	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

func exact(count int) outputretention.Omitted {
	return outputretention.Omitted{Kind: outputretention.OmittedExact, Count: count}
}

var noticeRef = NoticeRef{Locator: "/spill/output.txt", RetrievalHint: "Read the file."}

func TestNoticePreservesTheHistoricalSpelling(t *testing.T) {
	historical := "(Omitted 50000 bytes. Full formatted result stored at: /spill/output.txt. Read the file.)"
	eq(t, FormatSpillNotice(exact(50000), noticeRef, 0), historical)
	eq(t, HasSpillNotice(historical), true)
	eq(t, HasSpillNotice("failed\n[exit code: 7]\n\n"+historical), true)
}

func TestNoticeRecognizesEveryOmissionForm(t *testing.T) {
	for _, omitted := range []outputretention.Omitted{
		{Kind: outputretention.OmittedNone},
		{Kind: outputretention.OmittedUnknown},
		exact(0),
	} {
		notice := FormatSpillNotice(omitted, noticeRef, 0)
		eq(t, HasSpillNotice(notice), true)
		eq(t, HasSpillNotice("preview\n\n"+notice), true)
	}
}

func TestNoticeReportsWholeImageOmissions(t *testing.T) {
	notice := FormatSpillNotice(exact(12), noticeRef, 2)
	if !strings.Contains(notice, "Omitted 12 bytes. Omitted 2 images.") {
		t.Fatalf("image notice missing: %s", notice)
	}
	eq(t, HasSpillNotice(notice), true)
	eq(t, HasSpillNotice(strings.Replace(notice, "2 images", "02 images", 1)), false)
	eq(t, HasSpillNotice(strings.Replace(notice, "2 images", "9007199254740992 images", 1)), false)
}

func TestNoticeKeepsLocatorAndRetrievalTextOpaque(t *testing.T) {
	notice := FormatSpillNotice(exact(42), NoticeRef{
		Locator: "/spill/报告 (1).txt", RetrievalHint: "Read it.\n\n(additional guidance)",
	}, 0)
	eq(t, HasSpillNotice(notice), true)
	eq(t, HasSpillNotice("preview\n\n"+notice), true)
}

func TestNoticeScansRepeatedNonNoticePrefixes(t *testing.T) {
	prefix := strings.Repeat("\n\n(ordinary output", 20000)
	eq(t, HasSpillNotice(prefix+")"), false)
	notice := FormatSpillNotice(exact(42), noticeRef, 0)
	eq(t, HasSpillNotice(prefix+"\n\n"+notice), true)
}

func TestNoticeRejectsOrdinaryPartialAndMalformedText(t *testing.T) {
	notice := FormatSpillNotice(exact(42), noticeRef, 0)
	cases := []string{
		"", "ordinary output)", "(ordinary output)", "\n\n(ordinary output)", "prefix" + notice,
		notice[:len(notice)-1], notice + "\nother output",
		strings.Replace(notice, "42", "-1", 1), strings.Replace(notice, "42", "1.5", 1),
		strings.Replace(notice, "42", "0042", 1), strings.Replace(notice, "Omitted", "Ignored", 1),
		strings.Replace(notice, ". Read the file.", "", 1),
	}
	for _, text := range cases {
		if HasSpillNotice(text) {
			t.Fatalf("accepted non-notice text %q", text)
		}
	}
}
