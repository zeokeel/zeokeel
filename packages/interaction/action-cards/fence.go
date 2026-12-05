// Port of DSH packages/interaction/action-cards/src/fence.ts.
//
// Find the fenced blocks of answer text that offer action cards.

package actioncards

import (
	"regexp"
	"strconv"
	"strings"
)

// ActionCardFenceLanguage is the language of a block that offers a card,
// matched after lowercasing, as the Chat client dispatches fences.
const ActionCardFenceLanguage ActionCardFence = "action-card"

// opening: up to three spaces, optionally the marker of the list item the
// fence starts, then the fence and its info string.
var opening = regexp.MustCompile("^( {0,3})((?:[-+*]|\\d{1,9}[.)]) {1,4})?(`{3,}|~{3,})(.*)$")

var languageTail = regexp.MustCompile(`[^\w-][\s\S]*$`)

var lineBreak = regexp.MustCompile(`\r?\n`)

// openFence is an open fence: its closing line, its content indentation and,
// for a card block, the content read so far.
type openFence struct {
	closing *regexp.Regexp
	outdent *regexp.Regexp
	card    bool
	content []string
}

// languageOf is the lowercased leading letters, digits, `_` and `-` of an
// info string's first word.
func languageOf(info string) string {
	return strings.ToLower(languageTail.ReplaceAllString(strings.TrimSpace(info), ""))
}

// opened returns the fence a line opens, or nil.
func opened(line string) *openFence {
	match := opening.FindStringSubmatch(line)
	if match == nil {
		return nil
	}
	indent, item, marker, info := match[1], match[2], match[3], match[4]
	if strings.HasPrefix(marker, "`") && strings.Contains(info, "`") {
		return nil
	}
	// In a list item, content lines and the closing line are indented from
	// the item's content column.
	width := len(indent) + len(item)
	closingIndent := 3
	if item != "" {
		closingIndent += width
	}
	return &openFence{
		closing: regexp.MustCompile("^ {0," + strconv.Itoa(closingIndent) + "}" + regexp.QuoteMeta(marker[:1]) + "{" + strconv.Itoa(len(marker)) + ",}[ \\t]*$"),
		outdent: regexp.MustCompile("^ {0," + strconv.Itoa(width) + "}"),
		card:    languageOf(info) == ActionCardFenceLanguage,
	}
}

// ActionCardFences returns the contents of the fenced code blocks whose
// language is ActionCardFenceLanguage, in text order. A fence opens with at
// least three backticks or tildes after at most three spaces, optionally
// followed by the marker of the list item it starts. It closes at a line of
// the same character at least as long, indented at most three spaces past
// the list item's content column or, outside a list item, the line start; an
// unclosed fence runs to the end of the text. Content lines lose up to the
// opening's indentation, marker included. Fences in block quotes or indented
// four or more spaces are not read.
func ActionCardFences(text string) []string {
	found := []string{}
	var fence *openFence
	for _, line := range lineBreak.Split(text, -1) {
		switch {
		case fence == nil:
			fence = opened(line)
		case fence.closing.MatchString(line):
			if fence.card {
				found = append(found, strings.Join(fence.content, "\n"))
			}
			fence = nil
		case fence.card:
			fence.content = append(fence.content, fence.outdent.ReplaceAllString(line, ""))
		}
	}
	if fence != nil && fence.card {
		found = append(found, strings.Join(fence.content, "\n"))
	}
	return found
}
