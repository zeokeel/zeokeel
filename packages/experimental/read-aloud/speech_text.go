// Port of DSH packages/experimental/read-aloud/src/speech-text.ts.
//
// Reply Markdown reduced to the plain text that is read aloud.

package readaloud

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// jsSpace is JavaScript's `\s` class (RE2 `\s` is ASCII only).
const jsSpace = `[\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`

// inlineMathLimit is the longest inline formula, in code units, that is read
// as written; a longer one is skipped.
const inlineMathLimit = 20

var (
	spacesBeforeNewline = regexp.MustCompile(`[ \t]+\n`)
	repeatedNewlines    = regexp.MustCompile(`\n{2,}`)
	lineBreakSpacing    = regexp.MustCompile(jsSpace + `*\n` + jsSpace + `*`)
	unpairedMarkers     = regexp.MustCompile(`\*\*|__|~~`)
)

// SpeechText converts reply Markdown to the text a voice reads. Paragraphs,
// headings and list items become lines; emphasis, links and inline code keep
// their text; code blocks, tables, block formulas, images, HTML and footnotes
// are left out. It returns plain text with one line per block, or an empty
// string when nothing is readable prose.
func SpeechText(markdown string) string {
	text := spoken(parseMarkdown(withoutFormulas(markdown)))
	text = spacesBeforeNewline.ReplaceAllString(text, "\n")
	text = repeatedNewlines.ReplaceAllString(text, "\n")
	return strings.TrimFunc(text, jsWhitespace)
}

// jsWhitespace is the JavaScript `trim` / `\s` set.
func jsWhitespace(char rune) bool { return unicode.IsSpace(char) || char == 0xFEFF }

// withoutFormulas takes the formulas out of the source before it is parsed
// for speech. A short inline formula stays as literal text; a dollar inside
// code or HTML delimits nothing.
func withoutFormulas(markdown string) string {
	var result strings.Builder
	at := 0
	for _, literal := range literalRanges(parseMarkdown(markdown)) {
		result.WriteString(replaceFormulas(markdown[at:literal[0]]))
		result.WriteString(markdown[literal[0]:literal[1]])
		at = literal[1]
	}
	result.WriteString(replaceFormulas(markdown[at:]))
	return result.String()
}

// literalRanges are source ranges that the parser read as code or HTML, in
// document order.
func literalRanges(node *mdNode) [][2]int {
	if node.kind == nodeCode || node.kind == nodeInlineCode || node.kind == nodeHTML {
		return [][2]int{{node.start, node.end}}
	}
	var out [][2]int
	for _, child := range node.children {
		out = append(out, literalRanges(child)...)
	}
	// Document order: a container's children are already ordered, but table
	// rows and nested inline content are collected per node.
	sort.SliceStable(out, func(a, b int) bool { return out[a][0] < out[b][0] })
	return out
}

// replaceFormulas is DSH's `text.replace(FORMULA, spokenFormula)` with
//
//	FORMULA = /(?<!\\)\$\$[\s\S]+?\$\$|(?<!\\)\$(?!\s)([^$\n]+?)(?<!\s)\$(?!\d)/g
//
// spelled as a scanner, because RE2 has no lookaround: a block formula
// between `$$` pairs, or an inline formula between two `$` on one line; a
// backslash-escaped dollar is no delimiter. An inline formula follows
// Pandoc's rule, so that amounts of money stay text.
func replaceFormulas(text string) string {
	var out strings.Builder
	last := 0
	for index := 0; index < len(text); index++ {
		if text[index] != '$' || (index > 0 && text[index-1] == '\\') {
			continue
		}
		// Block formula: `$$`, at least one character, `$$`.
		if index+3 <= len(text) && text[index+1] == '$' {
			if end := strings.Index(text[index+3:], "$$"); end >= 0 {
				out.WriteString(text[last:index])
				last = index + 3 + end + 2
				index = last - 1
				continue
			}
		}
		// Inline formula.
		first, size := utf8.DecodeRuneInString(text[index+1:])
		if size == 0 || jsWhitespace(first) {
			continue
		}
		closing := -1
		for position := index + 1; position < len(text); position++ {
			if text[position] == '\n' {
				break
			}
			if text[position] == '$' {
				closing = position
				break
			}
		}
		if closing <= index+1 {
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(text[:closing])
		if jsWhitespace(before) || (closing+1 < len(text) && text[closing+1] >= '0' && text[closing+1] <= '9') {
			continue
		}
		out.WriteString(text[last:index])
		out.WriteString(spokenFormula(text[index+1 : closing]))
		last = closing + 1
		index = closing
	}
	out.WriteString(text[last:])
	return out.String()
}

// spokenFormula keeps a short inline formula with its ASCII punctuation
// escaped, so the parser reads no markup in it.
func spokenFormula(inline string) string {
	if len(utf16.Encode([]rune(inline))) > inlineMathLimit {
		return ""
	}
	var out strings.Builder
	for _, char := range inline {
		if char < 0x80 && strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", char) {
			out.WriteByte('\\')
		}
		out.WriteRune(char)
	}
	return out.String()
}

func children(node *mdNode) string {
	var out strings.Builder
	for _, child := range node.children {
		out.WriteString(spoken(child))
	}
	return out.String()
}

func spoken(node *mdNode) string {
	switch node.kind {
	// A source line break inside a paragraph is spacing, not a pause.
	// Emphasis markers the parser left unpaired are not read.
	case nodeText:
		return unpairedMarkers.ReplaceAllString(lineBreakSpacing.ReplaceAllString(node.value, " "), "")
	case nodeInlineCode:
		return node.value
	case nodeBreak:
		return "\n"
	case nodeParagraph, nodeHeading:
		return children(node) + "\n"
	case nodeRoot, nodeBlockquote, nodeList, nodeListItem, nodeEmphasis, nodeLink:
		return children(node)
	}
	// Every other node is left out: code, table, html, image, thematicBreak,
	// definitions, footnotes.
	return ""
}
