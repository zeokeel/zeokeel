// Port of DSH packages/spill/spill-policy/src/notice.ts.
//
// Browser-safe formatting and recognition of persisted spill-policy notices.

package spillpolicy

import (
	"regexp"
	"strconv"
	"strings"

	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

const (
	noticeOpen   = "("
	noticeClose  = ")"
	noticeLocate = " Full formatted result stored at: "
	noticeGuide  = ". "
	noticeSep    = "\n\n"
)

// exactOmission is `describeOmitted({kind:'exact', count:0}, 'bytes')`; its
// `0` and its suffix anchor the numeric recognition.
var exactOmission = outputretention.DescribeOmitted(outputretention.Omitted{Kind: outputretention.OmittedExact}, "bytes")

var (
	countOffset = strings.Index(exactOmission, "0")
	countSuffix = exactOmission[countOffset+1:]
	imageNotice = regexp.MustCompile(` Omitted ([1-9][0-9]*) images\.$`)
)

// NoticeRef is the saved-text locator and retrieval guidance a notice cites.
type NoticeRef struct {
	Locator       string
	RetrievalHint string
}

// FormatSpillNotice formats the notice appended to a retained preview,
// preserving its persisted spelling.
func FormatSpillNotice(omitted outputretention.Omitted, ref NoticeRef, images int) string {
	imageText := ""
	if images > 0 {
		imageText = " Omitted " + strconv.Itoa(images) + " images."
	}
	return noticeOpen + outputretention.DescribeOmitted(omitted, "bytes") + imageText +
		noticeLocate + ref.Locator + noticeGuide + ref.RetrievalHint + noticeClose
}

// isOmission recognizes one omission description.
func isOmission(text string) bool {
	if match := imageNotice.FindStringSubmatchIndex(text); match != nil {
		count := text[match[2]:match[3]]
		if !isSafeIntegerString(count) {
			return false
		}
		text = text[:match[0]]
	}
	if text == outputretention.DescribeOmitted(outputretention.Omitted{Kind: outputretention.OmittedNone}, "bytes") ||
		text == outputretention.DescribeOmitted(outputretention.Omitted{Kind: outputretention.OmittedUnknown}, "bytes") {
		return true
	}
	if len(text) <= countOffset+len(countSuffix) {
		return false
	}
	countText := text[countOffset : len(text)-len(countSuffix)]
	count, err := strconv.Atoi(countText)
	if err != nil || !isSafeIntegerString(countText) || count < 0 {
		return false
	}
	return text == outputretention.DescribeOmitted(outputretention.Omitted{Kind: outputretention.OmittedExact, Count: count}, "bytes")
}

// isSafeIntegerString reports a canonical non-negative safe integer spelling:
// digits only, no leading zeros (except "0"), and within 2^53-1.
func isSafeIntegerString(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return false
		}
	}
	if len(text) > 1 && text[0] == '0' {
		return false
	}
	value, err := strconv.ParseInt(text, 10, 64)
	return err == nil && value >= 0 && value <= 1<<53-1
}

// HasSpillNotice recognizes a final spill-policy notice in persisted text,
// including notice-only output. It identifies the text convention, not
// authenticated tool-output origin.
func HasSpillNotice(text string) bool {
	if !strings.HasSuffix(text, noticeClose) {
		return false
	}
	start := 0
	for {
		next := strings.Index(text[start:], noticeSep+noticeOpen)
		if next >= 0 {
			next += start
		}
		end := len(text) - len(noticeClose)
		if next >= 0 {
			end = next
		}
		candidate := text[start:end]
		location := strings.Index(candidate[min(len(noticeOpen), len(candidate)):], noticeLocate)
		if location >= 0 {
			location += min(len(noticeOpen), len(candidate))
		}
		if strings.HasPrefix(candidate, noticeOpen) && location >= 0 &&
			isOmission(candidate[len(noticeOpen):location]) {
			return strings.Contains(text[start+location+len(noticeLocate):], noticeGuide)
		}
		if next < 0 {
			return false
		}
		start = next + len(noticeSep)
	}
}
