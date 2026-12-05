// Port of DSH packages/experimental/timeline/src/prompt.ts (report roles and
// exclusion rules adapted from kermanx/dsh-progress-check, MIT).

package timeline

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// reportStyle: fixed writing constraints also apply when a user supplies a
// custom emphasis prompt.
const reportStyle = `Write a report only. Use ASD-STE100 clarity principles in the required language: plain words, active voice, and self-contained sentences. Name the affected capability or problem, the result, and its impact on the goal. Distinguish verified outcomes, findings from inspection, claims, and plans. Use only supported facts.
State what the work found or changed. For example, write "Import can erase saved notes without confirmation." Give counts only when they answer the user's question, and explain what they measure. Use names a reader can understand without the conversation. Omit internal identifiers, jargon, metaphors, and irrelevant implementation details.
Return only JSON: {"progress":["<result and impact>","<evidence>","<remaining gap or decided next step>"],"uncertainties":[],"userActions":[]}. Use 1–4 progress items, normally 3–4 when supported. Make the first item a standalone preview. Use later items for evidence, limits, or a decided next step. Preserve distinct findings in rollups and merge repeated results.
Each item is plain text on one line, at most 320 characters, or 160 for Chinese or Japanese. List up to two evidenced unresolved decisions in uncertainties. Label recommendations as proposals. List up to two useful actions the user can take in parallel now in userActions. Omit routine approvals and the agent's own work. Use empty arrays for groups with no applicable items.`

var (
	openFence  = regexp.MustCompile("^\\s*```(?:json)?\\s*\n")
	closeFence = regexp.MustCompile("\n```\\s*$")
)

// compactCount counts Han, Hiragana and Katakana code points.
func compactCount(value string) int {
	count := 0
	for _, r := range value {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			count++
		}
	}
	return count
}

type summaryLine struct {
	base     *zString
	language string
}

func (l summaryLine) parse(value any, path []any) (any, *zIssue) {
	parsed, issue := l.base.parse(value, path)
	if issue != nil {
		return nil, issue
	}
	text := parsed.(string)
	if l.language == "" && jsLen(text) > 160 && compactCount(text)*2 > jsLen(text) {
		return nil, &zIssue{Path: path, Message: "Use at most 160 characters for Chinese or Japanese"}
	}
	if strings.Contains(text, "\n") || strings.Contains(text, "`") {
		return nil, &zIssue{Path: path, Message: "Use plain text without newlines or code"}
	}
	return text, nil
}

// parseSummary validates the compact output without rejecting older, longer
// durable reports on replay. language "" is no required language.
func parseSummary(text, language string) (Summary, error) {
	limit := 320
	if language == "zh-CN" || language == "ja" {
		limit = 160
	}
	line := summaryLine{base: zStr().Trim().Min(1).Max(limit), language: language}
	schema := zObject(
		zF("progress", zArray(line).Min(1).Max(4)),
		zF("uncertainties", zArray(line).Max(2)),
		zF("userActions", zArray(line).Max(2)),
	).Strict()
	stripped := closeFence.ReplaceAllString(openFence.ReplaceAllString(text, ""), "")
	value, err := sf.ParseJSON([]byte(stripped))
	if err != nil {
		return Summary{}, errors.New(jsonParseMessage(err))
	}
	return zDecode[Summary](schema, value)
}

func jsonParseMessage(err error) string { return err.Error() }
