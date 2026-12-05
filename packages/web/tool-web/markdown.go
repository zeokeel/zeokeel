// Port of the HTML→markdown conversion DSH packages/web/tool-web/src/fetch.ts
// performs with turndown 7.2.5 (`headingStyle: 'atx'`, `codeBlockStyle:
// 'fenced'`, `bulletListMarker: '-'`) and `@joplin/turndown-plugin-gfm` 1.0.67,
// plus the package's own `removeNonVisibleContent`,
// `tableCellWithoutSpanExpansion` and `tableRowWithoutSpanExpansion` rules.
//
// Turndown's algorithm is reproduced rule for rule: one collapse pass over the
// parsed tree, a depth-first walk producing one replacement per node, `join`'s
// newline bookkeeping between neighbors, and the final trim. Domino (turndown's
// HTML parser) is replaced by `golang.org/x/net/html`; both build an HTML5 tree,
// which is what the table rules below rely on (implied `tbody`, implicit cell
// structure).

package toolweb

import (
	"bytes"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Fixed model-facing presentation options of DSH's converter (not deployment
// tunables).
const (
	mdBulletListMarker = "-"
	mdEmDelimiter      = "_"
	mdStrongDelimiter  = "**"
	mdHorizontalRule   = "* * *"
	mdFence            = "```"
	mdLineBreak        = "  "
)

// errNoTurndownRoot reports a fragment whose conversion root cannot be found
// (domino would throw the same way).
var errNoTurndownRoot = errors.New("turndown: no conversion root")

// mdBlockElements are turndown's block-level element names.
var mdBlockElements = setOf(
	"address", "article", "aside", "audio", "blockquote", "body", "canvas",
	"center", "dd", "dir", "div", "dl", "dt", "fieldset", "figcaption",
	"figure", "footer", "form", "frameset", "h1", "h2", "h3", "h4", "h5", "h6",
	"header", "hgroup", "hr", "html", "isindex", "li", "main", "menu", "nav",
	"noframes", "noscript", "ol", "output", "p", "pre", "section", "table",
	"tbody", "td", "tfoot", "th", "thead", "tr", "ul",
)

// mdVoidElements never take a closing tag.
var mdVoidElements = setOf(
	"area", "base", "br", "col", "command", "embed", "hr", "img", "input",
	"keygen", "link", "meta", "param", "source", "track", "wbr",
)

// mdMeaningfulWhenBlankElements stay meaningful while holding no text.
var mdMeaningfulWhenBlankElements = setOf(
	"a", "table", "thead", "tbody", "tfoot", "th", "td", "iframe", "script",
	"audio", "video",
)

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// markdownEscapes are turndown's text-node escapes, applied in order. An
// anchored pattern replaces only at the start of the text (JavaScript's
// `replace(/…/g)` on a pattern without `m` does the same).
var markdownEscapes = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`\\`), `\\`},
	{regexp.MustCompile(`\*`), `\*`},
	{regexp.MustCompile(`^-`), `\-`},
	{regexp.MustCompile(`^\+ `), `\+ `},
	{regexp.MustCompile(`^(=+)`), `\${1}`},
	{regexp.MustCompile(`^(#{1,6}) `), `\${1} `},
	{regexp.MustCompile("`"), "\\`"},
	{regexp.MustCompile(`^~~~`), `\~~~`},
	{regexp.MustCompile(`\[`), `\[`},
	{regexp.MustCompile(`\]`), `\]`},
	{regexp.MustCompile(`^>`), `\>`},
	{regexp.MustCompile(`_`), `\_`},
	{regexp.MustCompile(`^(\d+)\. `), `${1}\. `},
}

var (
	jsWhitespaceOnly = regexp.MustCompile(`^` + jsWhitespaceClass + `*$`)
	jsTrailingTrim   = regexp.MustCompile(jsWhitespaceClass + `+$`)
	jsLeadingTrim    = regexp.MustCompile(`^[\t\r\n]+`)
	jsCollapseSpaces = regexp.MustCompile(`[ \r\n\t]+`)
	jsWhitespaceRun  = regexp.MustCompile(jsWhitespaceClass + `+`)
	jsNewlineRuns    = regexp.MustCompile(`\n+`)
	jsImportantTail  = regexp.MustCompile(`\s*!important\s*$`)
	jsLanguageClass  = regexp.MustCompile(`language-(\S+)`)
	jsHighlightClass = regexp.MustCompile(`highlight-(?:text|source)-([a-z0-9]+)`)
	jsPipeRuns       = regexp.MustCompile(`\|+`)
	jsMarkdownLine   = regexp.MustCompile(`(?m)^`)
	jsDividerProbe   = regexp.MustCompile(`\| :?---`)
	jsBacktickRuns   = regexp.MustCompile("`+")
	jsInlineNewlines = regexp.MustCompile(`\r?\n|\r`)
	jsAttributeLines = regexp.MustCompile(`(\n+\s*)+`)
	jsDestination    = regexp.MustCompile(`([<>()])`)
	jsTableCaption   = regexp.MustCompile(`(?i)^caption$`)
)

// jsWhitespaceClass is the JavaScript `\s` class (WhiteSpace plus
// LineTerminator), which Go's `\s` does not match exactly.
const jsWhitespaceClass = `[\t\n\v\f\r \x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// isJSWhitespace reports whether r is JavaScript whitespace.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u0085', '\u00a0', '\u1680',
		'\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}

// jsTrim is String.prototype.trim for one string.
func jsTrim(text string) string {
	return strings.TrimFunc(text, isJSWhitespace)
}

// escapeMarkdown escapes markdown syntax in one text node's data.
func escapeMarkdown(text string) string {
	for _, escape := range markdownEscapes {
		text = escape.pattern.ReplaceAllString(text, escape.replacement)
	}
	return text
}

// trimTrailingNewlines is turndown's trailing-`\n` trim (newlines only).
func trimTrailingNewlines(text string) string {
	end := len(text)
	for end > 0 && text[end-1] == '\n' {
		end--
	}
	return text[:end]
}

// trimLeadingNewlines is turndown's leading-`\n` trim.
func trimLeadingNewlines(text string) string {
	return strings.TrimLeft(text, "\n")
}

// trimNewlines trims newlines on both sides.
func trimNewlines(text string) string {
	return trimTrailingNewlines(trimLeadingNewlines(text))
}

// utf16Length is the JavaScript string length of text.
func utf16Length(text string) int {
	return len(utf16.Encode([]rune(text)))
}

// padEnd pads text with spaces to at least width UTF-16 code units.
func padEnd(text string, width int) string {
	if length := utf16Length(text); length < width {
		return text + strings.Repeat(" ", width-length)
	}
	return text
}

// --- DOM helpers over golang.org/x/net/html ---

// tagName is the uppercase element name turndown compares against ("" for
// non-element nodes).
func tagName(node *html.Node) string {
	if node == nil || node.Type != html.ElementNode {
		return ""
	}
	return strings.ToUpper(node.Data)
}

// attribute reads one attribute value (element nodes only).
func attribute(node *html.Node, name string) (string, bool) {
	if node == nil || node.Type != html.ElementNode {
		return "", false
	}
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val, true
		}
	}
	return "", false
}

// attrValue is `getAttribute`: the value or "".
func attrValue(node *html.Node, name string) string {
	value, _ := attribute(node, name)
	return value
}

// textContent concatenates every descendant text node's data.
func textContent(node *html.Node) string {
	if node == nil {
		return ""
	}
	if node.Type == html.TextNode {
		return node.Data
	}
	var builder strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			switch child.Type {
			case html.TextNode:
				builder.WriteString(child.Data)
			case html.ElementNode:
				walk(child)
			}
		}
	}
	walk(node)
	return builder.String()
}

// descendantHas is `getElementsByTagName(...).length > 0` over every name.
func descendantHas(node *html.Node, names map[string]bool) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if names[strings.ToLower(child.Data)] || descendantHas(child, names) {
			return true
		}
	}
	return false
}

// firstDescendant is `querySelector(name)` for the direct tag name.
func firstDescendant(node *html.Node, pattern *regexp.Regexp) *html.Node {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if pattern.MatchString(child.Data) {
			return child
		}
		if found := firstDescendant(child, pattern); found != nil {
			return found
		}
	}
	return nil
}

// removeChild detaches one node from its parent.
func removeChild(node *html.Node) {
	if node.Parent != nil {
		node.Parent.RemoveChild(node)
	}
}

// lastElementChild is `parent.lastElementChild`.
func lastElementChild(node *html.Node) *html.Node {
	var last *html.Node
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			last = child
		}
	}
	return last
}

// childIndexOf is `Array.prototype.indexOf.call(parent.childNodes, node)`.
func childIndexOf(parent, node *html.Node) int {
	if parent == nil {
		return -1
	}
	index := 0
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if child == node {
			return index
		}
		index++
	}
	return -1
}

// childNodes is `parent.childNodes`.
func childNodes(parent *html.Node) []*html.Node {
	var list []*html.Node
	if parent == nil {
		return list
	}
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		list = append(list, child)
	}
	return list
}

// --- the collapse pass ---

// collapseWhitespace is turndown's collapse pass: it normalizes every run of
// ASCII whitespace in text nodes to one space, drops the spaces that would sit
// against a block boundary, and removes comments and processing instructions.
func collapseWhitespace(root *html.Node) {
	if root.FirstChild == nil || tagName(root) == "PRE" {
		return
	}
	var prevText *html.Node
	keepLeadingWS := false
	var prev *html.Node
	node := collapseNext(prev, root)
	for node != nil && node != root {
		switch node.Type {
		case html.TextNode:
			text := jsCollapseSpaces.ReplaceAllString(node.Data, " ")
			if (prevText == nil || strings.HasSuffix(prevText.Data, " ")) && !keepLeadingWS && strings.HasPrefix(text, " ") {
				text = text[1:]
			}
			if text == "" {
				node = removeAndNext(node)
				continue
			}
			node.Data = text
			prevText = node
		case html.ElementNode:
			name := strings.ToLower(node.Data)
			switch {
			case mdBlockElements[name] || name == "br":
				if prevText != nil {
					prevText.Data = strings.TrimSuffix(prevText.Data, " ")
				}
				prevText = nil
				keepLeadingWS = false
			case mdVoidElements[name] || name == "pre":
				prevText = nil
				keepLeadingWS = true
			case prevText != nil:
				keepLeadingWS = false
			}
		default:
			node = removeAndNext(node)
			continue
		}
		nextNode := collapseNext(prev, node)
		prev = node
		node = nextNode
	}
	if prevText != nil {
		prevText.Data = strings.TrimSuffix(prevText.Data, " ")
		if prevText.Data == "" {
			removeChild(prevText)
		}
	}
}

// removeAndNext is turndown's `remove` helper: detach and answer the successor
// (next sibling or the parent).
func removeAndNext(node *html.Node) *html.Node {
	next := node.NextSibling
	if next == nil {
		next = node.Parent
	}
	removeChild(node)
	return next
}

// collapseNext is turndown's `next(prev, current, isPre)` traversal: descend
// unless the previous node was a child of the current one (that subtree is
// done) or the current node is a PRE.
func collapseNext(prev, current *html.Node) *html.Node {
	if current == nil {
		return nil
	}
	if (prev != nil && prev.Parent == current) || tagName(current) == "PRE" {
		if current.NextSibling != nil {
			return current.NextSibling
		}
		return current.Parent
	}
	if current.FirstChild != nil {
		return current.FirstChild
	}
	if current.NextSibling != nil {
		return current.NextSibling
	}
	return current.Parent
}

// --- node classification ---

// isBlock is turndown's `isBlock`.
func isBlock(node *html.Node) bool {
	return mdBlockElements[strings.ToLower(tagName(node))]
}

// isVoid is turndown's `isVoid`.
func isVoid(node *html.Node) bool {
	return mdVoidElements[strings.ToLower(tagName(node))]
}

// isMeaningfulWhenBlank is turndown's same-named predicate.
func isMeaningfulWhenBlank(node *html.Node) bool {
	return mdMeaningfulWhenBlankElements[strings.ToLower(tagName(node))]
}

// isBlank is turndown's `Node.isBlank`.
func isBlank(node *html.Node) bool {
	return !isVoid(node) && !isMeaningfulWhenBlank(node) &&
		jsWhitespaceOnly.MatchString(textContent(node)) &&
		!descendantHas(node, mdVoidElements) &&
		!descendantHas(node, mdMeaningfulWhenBlankElements)
}

// edgesOf is turndown's `edgeWhitespace`: the leading and trailing whitespace
// of one string, each split into its ASCII part and the remaining JavaScript
// whitespace.
type edgesOf struct {
	leading          string
	leadingAscii     string
	leadingNonAscii  string
	trailing         string
	trailingNonAscii string
	trailingAscii    string
}

// classifyEdgeWhitespace computes turndown's edge whitespace.
func classifyEdgeWhitespace(text string) edgesOf {
	var edges edgesOf
	// A whitespace-only string has its whole text as the leading edge and no
	// trailing edge.
	if text == "" || jsWhitespaceOnly.MatchString(text) {
		ascii := 0
		for ascii < len(text) && isAsciiWhitespace(text[ascii]) {
			ascii++
		}
		edges.leading = text
		edges.leadingAscii = text[:ascii]
		edges.leadingNonAscii = text[ascii:]
		return edges
	}
	start := 0
	for start < len(text) && isAsciiWhitespace(text[start]) {
		start++
	}
	nonAsciiStart := start
	for nonAsciiStart < len(text) {
		r, size := utf8.DecodeRuneInString(text[nonAsciiStart:])
		if !isJSWhitespace(r) {
			break
		}
		nonAsciiStart += size
	}
	edges.leading = text[:nonAsciiStart]
	edges.leadingAscii = text[:start]
	edges.leadingNonAscii = text[start:nonAsciiStart]

	end := len(text)
	for end > 0 && isAsciiWhitespace(text[end-1]) {
		end--
	}
	nonAsciiEnd := end
	for nonAsciiEnd > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:nonAsciiEnd])
		if !isJSWhitespace(r) {
			break
		}
		nonAsciiEnd -= size
	}
	edges.trailing = text[nonAsciiEnd:]
	edges.trailingAscii = text[end:]
	edges.trailingNonAscii = text[nonAsciiEnd:end]
	return edges
}

// isAsciiWhitespace is turndown's `[ \t\r\n]`.
func isAsciiWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// flankingWhitespace is turndown's `flankingWhitespace`.
func flankingWhitespace(node *html.Node) (string, string) {
	if isBlock(node) {
		return "", ""
	}
	edges := classifyEdgeWhitespace(textContent(node))
	if edges.leadingAscii != "" && isFlankedByWhitespace("left", node) {
		edges.leading = edges.leadingNonAscii
	}
	if edges.trailingAscii != "" && isFlankedByWhitespace("right", node) {
		edges.trailing = edges.trailingNonAscii
	}
	return edges.leading, edges.trailing
}

// isFlankedByWhitespace is turndown's `isFlankedByWhitespace`.
func isFlankedByWhitespace(side string, node *html.Node) bool {
	sibling := node.NextSibling
	if side == "left" {
		sibling = node.PrevSibling
	}
	if sibling == nil {
		return false
	}
	switch sibling.Type {
	case html.TextNode:
		if side == "left" {
			return strings.HasSuffix(sibling.Data, " ")
		}
		return strings.HasPrefix(sibling.Data, " ")
	case html.ElementNode:
		if isBlock(sibling) {
			return false
		}
		text := textContent(sibling)
		if side == "left" {
			return strings.HasSuffix(text, " ")
		}
		return strings.HasPrefix(text, " ")
	}
	return false
}

// --- the conversion ---

// converter carries turndown's per-run state (the reference-link table, unused
// by the inlined link style, is omitted).
type converter struct{}

// join is turndown's `join`: it merges one replacement into the accumulated
// output, keeping at most two newlines between them.
func join(output, replacement string) string {
	trimmedOutput := trimTrailingNewlines(output)
	trimmedReplacement := trimLeadingNewlines(replacement)
	newlines := len(output) - len(trimmedOutput)
	if other := len(replacement) - len(trimmedReplacement); other > newlines {
		newlines = other
	}
	if newlines > 2 {
		newlines = 2
	}
	if newlines < 0 {
		newlines = 0
	}
	return trimmedOutput + strings.Repeat("\n", newlines) + trimmedReplacement
}

// process converts one node's children, in order.
func (c *converter) process(node *html.Node, inCode bool) string {
	output := ""
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		var replacement string
		switch child.Type {
		case html.TextNode:
			if inCode {
				replacement = child.Data
			} else {
				replacement = escapeMarkdown(child.Data)
			}
		case html.ElementNode:
			replacement = c.replacementForNode(child, inCode)
		}
		output = join(output, replacement)
	}
	return output
}

// replacementForNode converts one element through the rule that matches it.
func (c *converter) replacementForNode(node *html.Node, parentInCode bool) string {
	inCode := parentInCode || tagName(node) == "CODE"
	content := c.process(node, inCode)
	leading, trailing := flankingWhitespace(node)
	if leading != "" || trailing != "" {
		content = jsTrim(content)
	}
	return leading + c.replacement(node, content) + trailing
}

// replacement dispatches one element to its rule, in turndown's rule order.
func (c *converter) replacement(node *html.Node, content string) string {
	name := strings.ToLower(tagName(node))
	if isBlank(node) {
		if isBlock(node) {
			return "\n\n"
		}
		return ""
	}
	switch name {
	case "tr":
		return mdTableRow(node, content)
	case "th", "td":
		return mdTableCell(node, content)
	}
	if isNonVisible(node) {
		return ""
	}
	if isTaskListItem(node) {
		return mdTaskListItem(node)
	}
	switch name {
	case "thead", "tbody", "tfoot":
		return content
	case "colgroup", "col", "caption":
		return ""
	case "table":
		return mdTable(node, content)
	case "del", "s", "strike":
		return "~~" + content + "~~"
	}
	if language, ok := highlightedCodeBlockLanguage(node); ok {
		return "\n\n" + mdFence + language + "\n" + textContent(node.FirstChild) + "\n" + mdFence + "\n\n"
	}
	switch name {
	case "p":
		return "\n\n" + content + "\n\n"
	case "br":
		return mdLineBreak + "\n"
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(name[1] - '0')
		return "\n\n" + strings.Repeat("#", level) + " " + content + "\n\n"
	case "blockquote":
		quoted := jsMarkdownLine.ReplaceAllString(trimNewlines(content), "> ")
		return "\n\n" + quoted + "\n\n"
	case "ul", "ol":
		if parent := node.Parent; parent != nil && tagName(parent) == "LI" && lastElementChild(parent) == node {
			return "\n" + content
		}
		return "\n\n" + content + "\n\n"
	case "li":
		return mdListItem(node, content)
	case "pre":
		if first := node.FirstChild; first != nil && tagName(first) == "CODE" {
			return mdFencedCodeBlock(first)
		}
	case "hr":
		return "\n\n" + mdHorizontalRule + "\n\n"
	case "a":
		if attrValue(node, "href") != "" {
			return mdInlineLink(content, node)
		}
	case "em", "i":
		if jsTrim(content) == "" {
			return ""
		}
		return mdEmDelimiter + content + mdEmDelimiter
	case "strong", "b":
		if jsTrim(content) == "" {
			return ""
		}
		return mdStrongDelimiter + content + mdStrongDelimiter
	case "code":
		if !isCodeBlock(node) {
			return mdCodeSpan(content)
		}
	case "img":
		return mdImage(node)
	}
	if isBlock(node) {
		return "\n\n" + content + "\n\n"
	}
	return content
}

// isCodeBlock is turndown's `code` rule exclusion: a CODE whose parent is a PRE
// and that has no siblings is a block.
func isCodeBlock(node *html.Node) bool {
	hasSiblings := node.PrevSibling != nil || node.NextSibling != nil
	return node.Parent != nil && tagName(node.Parent) == "PRE" && !hasSiblings
}

// mdCodeSpan renders an inline `code` span.
func mdCodeSpan(content string) string {
	if content == "" {
		return ""
	}
	content = jsInlineNewlines.ReplaceAllString(content, " ")
	extraSpace := ""
	if strings.HasPrefix(content, "`") || strings.HasSuffix(content, "`") || hasSpacePaddedContent(content) {
		extraSpace = " "
	}
	delimiter := "`"
	for {
		collides := false
		for _, run := range jsBacktickRuns.FindAllString(content, -1) {
			if run == delimiter {
				collides = true
				break
			}
		}
		if !collides {
			break
		}
		delimiter += "`"
	}
	return delimiter + extraSpace + content + extraSpace + delimiter
}

// hasSpacePaddedContent is turndown's `/^ .*?[^ ].* $/` test.
func hasSpacePaddedContent(content string) bool {
	if len(content) < 3 || content[0] != ' ' || content[len(content)-1] != ' ' {
		return false
	}
	for _, r := range content[1 : len(content)-1] {
		if r != ' ' {
			return true
		}
	}
	return false
}

// mdFencedCodeBlock renders a `pre > code` block with a fence longer than any
// fence-looking run inside the code.
func mdFencedCodeBlock(code *html.Node) string {
	language := ""
	if match := jsLanguageClass.FindStringSubmatch(attrValue(code, "class")); match != nil {
		language = match[1]
	}
	text := textContent(code)
	fenceSize := 3
	fenceChar := mdFence[:1]
	probe := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(fenceChar) + `{3,}`)
	for _, match := range probe.FindAllString(text, -1) {
		if len(match) >= fenceSize {
			fenceSize = len(match) + 1
		}
	}
	fence := strings.Repeat(fenceChar, fenceSize)
	return "\n\n" + fence + language + "\n" + strings.TrimSuffix(text, "\n") + "\n" + fence + "\n\n"
}

// mdInlineLink renders an inline markdown link.
func mdInlineLink(content string, node *html.Node) string {
	href := escapeLinkDestination(attrValue(node, "href"))
	title := escapeLinkTitle(cleanAttribute(attrValue(node, "title")))
	titlePart := ""
	if title != "" {
		titlePart = ` "` + title + `"`
	}
	return "[" + content + "](" + href + titlePart + ")"
}

// mdImage renders an image, dropping one without a source.
func mdImage(node *html.Node) string {
	alt := escapeMarkdown(cleanAttribute(attrValue(node, "alt")))
	source := escapeLinkDestination(attrValue(node, "src"))
	title := cleanAttribute(attrValue(node, "title"))
	titlePart := ""
	if title != "" {
		titlePart = ` "` + escapeLinkTitle(title) + `"`
	}
	if source == "" {
		return ""
	}
	return "![" + alt + "](" + source + titlePart + ")"
}

// cleanAttribute collapses internal newline runs in one attribute.
func cleanAttribute(attribute string) string {
	if attribute == "" {
		return ""
	}
	return jsAttributeLines.ReplaceAllString(attribute, "\n")
}

// escapeLinkDestination escapes a link destination the way turndown does.
func escapeLinkDestination(destination string) string {
	escaped := jsDestination.ReplaceAllString(destination, `\$1`)
	if strings.Contains(escaped, " ") {
		return "<" + escaped + ">"
	}
	return escaped
}

// escapeLinkTitle escapes double quotes in a link title.
func escapeLinkTitle(title string) string {
	return strings.ReplaceAll(title, `"`, `\"`)
}

// mdListItem renders one list item, indenting continuation lines under the
// marker.
func mdListItem(node *html.Node, content string) string {
	prefix := mdBulletListMarker + "   "
	if parent := node.Parent; parent != nil && tagName(parent) == "OL" {
		index := 0
		for position, child := range childNodes(parent) {
			if child == node {
				index = position
				break
			}
		}
		number := float64(index + 1)
		if startText, ok := attribute(parent, "start"); ok {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(startText), 64)
			if err == nil {
				number = parsed + float64(index)
			} else {
				number = math.NaN()
			}
		}
		prefix = jsNumberString(number) + ".  "
	}
	isParagraph := strings.HasSuffix(content, "\n")
	content = trimNewlines(content)
	if isParagraph {
		content += "\n"
	}
	content = strings.ReplaceAll(content, "\n", "\n"+strings.Repeat(" ", len(prefix)))
	if node.NextSibling != nil {
		return prefix + content + "\n"
	}
	return prefix + content
}

// jsNumberString formats a number the way JavaScript's String(number) does for
// the integer values a list start produces (including "NaN").
func jsNumberString(value float64) string {
	if value != value {
		return "NaN"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// --- visibility and task lists ---

// isNonVisible is the package's `removeNonVisibleContent` filter.
func isNonVisible(node *html.Node) bool {
	name := strings.ToLower(tagName(node))
	switch name {
	case "script", "style", "noscript", "template", "iframe", "object", "embed":
		return true
	}
	if _, hidden := attribute(node, "hidden"); hidden {
		return true
	}
	if strings.ToLower(attrValue(node, "aria-hidden")) == "true" {
		return true
	}
	if name == "input" && strings.ToLower(attrValue(node, "type")) == "hidden" {
		return true
	}
	for _, declaration := range strings.Split(attrValue(node, "style"), ";") {
		separator := strings.Index(declaration, ":")
		if separator == -1 {
			continue
		}
		property := strings.ToLower(strings.TrimSpace(declaration[:separator]))
		value := strings.ToLower(strings.TrimSpace(declaration[separator+1:]))
		value = jsImportantTail.ReplaceAllString(value, "")
		if property == "display" && value == "none" {
			return true
		}
		if property == "visibility" && (value == "hidden" || value == "collapse") {
			return true
		}
	}
	return false
}

// isTaskListItem is the gfm plugin's task-list checkbox filter: a checkbox
// input inside a list item (directly, under a label, or under a span).
func isTaskListItem(node *html.Node) bool {
	name := strings.ToLower(tagName(node))
	if name != "input" && strings.ToLower(attrValue(node, "role")) != "checkbox" {
		return false
	}
	if name == "input" && strings.ToLower(attrValue(node, "type")) != "checkbox" {
		return false
	}
	parent := node.Parent
	if parent == nil {
		return false
	}
	switch tagName(parent) {
	case "LI":
		return true
	case "LABEL", "SPAN":
		grandparent := parent.Parent
		return grandparent != nil && tagName(grandparent) == "LI"
	}
	return false
}

// mdTaskListItem renders a task-list checkbox.
func mdTaskListItem(node *html.Node) string {
	checked := false
	if tagName(node) == "INPUT" {
		_, checked = attribute(node, "checked")
	} else {
		checked = strings.ToLower(attrValue(node, "aria-checked")) == "true"
	}
	if checked {
		return "[x] "
	}
	return "[ ] "
}

// highlightedCodeBlockLanguage is the gfm plugin's `highlightedCodeBlock` match.
func highlightedCodeBlockLanguage(node *html.Node) (string, bool) {
	if tagName(node) != "DIV" {
		return "", false
	}
	match := jsHighlightClass.FindStringSubmatch(attrValue(node, "class"))
	if match == nil {
		return "", false
	}
	first := node.FirstChild
	if first == nil || tagName(first) != "PRE" {
		return "", false
	}
	return match[1], true
}

// --- tables ---

// tableRows collects `table.rows`: the rows of the table and of its sections.
func tableRows(table *html.Node) []*html.Node {
	var rows []*html.Node
	for _, child := range childNodes(table) {
		if child.Type != html.ElementNode {
			continue
		}
		switch tagName(child) {
		case "TR":
			rows = append(rows, child)
		case "THEAD", "TBODY", "TFOOT":
			for _, row := range childNodes(child) {
				if tagName(row) == "TR" {
					rows = append(rows, row)
				}
			}
		}
	}
	return rows
}

// tableCells is `row.cells`: the row's TH and TD children.
func tableCells(row *html.Node) []*html.Node {
	var cells []*html.Node
	for _, child := range childNodes(row) {
		switch tagName(child) {
		case "TH", "TD":
			cells = append(cells, child)
		}
	}
	return cells
}

// renderTableCell is the package's `renderTableCell`.
func renderTableCell(content string, index int) string {
	prefix := " "
	if index == 0 {
		prefix = "| "
	}
	escaped := strings.TrimSpace(content)
	escaped = strings.ReplaceAll(escaped, "\n\r", "<br>")
	escaped = strings.ReplaceAll(escaped, "\n", "<br>")
	escaped = jsPipeRuns.ReplaceAllString(escaped, `\|`)
	escaped = padEnd(escaped, 3)
	return prefix + escaped + " |"
}

// isTableHeadingRow is the package's `isTableHeadingRow`.
func isTableHeadingRow(row *html.Node) bool {
	section := row.Parent
	if section == nil || section.Parent == nil {
		return false
	}
	table := section.Parent
	headingSection := tagName(section) == "THEAD"
	var firstRow *html.Node
	if rows := tableRows(table); len(rows) > 0 {
		firstRow = rows[0]
	}
	if !headingSection && firstRow != row {
		return false
	}
	for _, cell := range tableCells(row) {
		if tagName(cell) != "TH" {
			return false
		}
	}
	return true
}

// tableBorder is the package's `tableBorder` (the GFM separator marker).
func tableBorder(cell *html.Node) string {
	alignment := strings.ToLower(attrValue(cell, "align"))
	if alignment == "" {
		alignment = strings.ToLower(styleTextAlign(attrValue(cell, "style")))
	}
	switch alignment {
	case "left":
		return ":---"
	case "right":
		return "---:"
	case "center":
		return ":---:"
	}
	return "---"
}

// styleTextAlign is the DOM's `element.style.textAlign` for one style
// attribute: the last `text-align` declaration, when any.
func styleTextAlign(style string) string {
	value := ""
	for _, declaration := range strings.Split(style, ";") {
		separator := strings.Index(declaration, ":")
		if separator == -1 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(declaration[:separator]), "text-align") {
			value = strings.TrimSpace(declaration[separator+1:])
			value = jsImportantTail.ReplaceAllString(value, "")
		}
	}
	return value
}

// mdTableRow is the package's `tableRowWithoutSpanExpansion` rule.
func mdTableRow(row *html.Node, content string) string {
	border := ""
	if isTableHeadingRow(row) {
		var builder strings.Builder
		for index, cell := range tableCells(row) {
			builder.WriteString(renderTableCell(tableBorder(cell), index))
		}
		border = builder.String()
	}
	if border != "" {
		return "\n" + content + "\n" + border
	}
	return "\n" + content
}

// mdTableCell is the package's `tableCellWithoutSpanExpansion` rule.
func mdTableCell(cell *html.Node, content string) string {
	return renderTableCell(content, childIndexOf(cell.Parent, cell))
}

// gfmAlignment is the gfm plugin's `getAlignment`.
func gfmAlignment(node *html.Node) string {
	if node == nil || node.Type != html.ElementNode {
		return ""
	}
	alignment := strings.ToLower(attrValue(node, "align"))
	if alignment == "" {
		alignment = strings.ToLower(styleTextAlign(attrValue(node, "style")))
	}
	return alignment
}

// gfmBorder is the gfm plugin's `getBorder`.
func gfmBorder(alignment string) string {
	switch alignment {
	case "left":
		return ":---"
	case "right":
		return "---:"
	case "center":
		return ":---:"
	}
	return "---"
}

// gfmColumnAlignment is the gfm plugin's `getColumnAlignment` vote.
func gfmColumnAlignment(table *html.Node, columnIndex int) string {
	votes := map[string]int{"": 0, "left": 0, "right": 0, "center": 0}
	alignment := ""
	for _, row := range tableRows(table) {
		nodes := childNodes(row)
		if columnIndex >= len(nodes) {
			continue
		}
		cellAlignment := gfmAlignment(nodes[columnIndex])
		votes[cellAlignment]++
		if votes[cellAlignment] > votes[alignment] {
			alignment = cellAlignment
		}
	}
	return alignment
}

// gfmColumnCount is the gfm plugin's `tableColCount`.
func gfmColumnCount(table *html.Node) int {
	maxColumns := 0
	for _, row := range tableRows(table) {
		if columns := len(childNodes(row)); columns > maxColumns {
			maxColumns = columns
		}
	}
	return maxColumns
}

// containsNestedTable is the gfm plugin's `nodeContainsTable`.
func containsNestedTable(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if tagName(child) == "TABLE" || containsNestedTable(child) {
			return true
		}
	}
	return false
}

// tableShouldBeSkipped is the gfm plugin's `tableShouldBeSkipped`: a one-cell
// table or one containing a nested table renders as plain paragraphs.
func tableShouldBeSkipped(table *html.Node) bool {
	if table == nil {
		return true
	}
	rows := tableRows(table)
	if len(rows) == 1 && len(childNodes(rows[0])) <= 1 {
		return true
	}
	return containsNestedTable(table)
}

// tableShouldBeHTML is the gfm plugin's `tableShouldBeHtml` for the shipped
// options (no `preserveNestedTables` / `preserveTableStyles`, and its
// `isCodeBlock` hook is unset, so only the block-content probe remains).
func tableShouldBeHTML(table *html.Node) bool {
	return descendantHas(table, setOf("ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6", "hr", "blockquote"))
}

// nodeParentDiv is the gfm plugin's `nodeParentDiv`.
func nodeParentDiv(node *html.Node) *html.Node {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if tagName(parent) == "DIV" {
			return parent
		}
	}
	return nil
}

// hasClass reports one class token in an element's class attribute.
func hasClass(node *html.Node, class string) bool {
	for _, token := range strings.Fields(attrValue(node, "class")) {
		if token == class {
			return true
		}
	}
	return false
}

// outerHTML serializes one subtree.
func outerHTML(node *html.Node) string {
	var buffer bytes.Buffer
	if err := html.Render(&buffer, node); err != nil {
		return ""
	}
	return buffer.String()
}

// mdTable is the gfm plugin's `table` rule.
func mdTable(table *html.Node, content string) string {
	if tableShouldBeHTML(table) {
		serialized := outerHTML(table)
		if parent := nodeParentDiv(table); parent == nil || !hasClass(parent, "joplin-table-wrapper") {
			return "\n\n" + `<div class="joplin-table-wrapper">` + serialized + "</div>\n\n"
		}
		return serialized
	}
	if tableShouldBeSkipped(table) {
		return content
	}
	// Ensure there are no blank lines.
	content = jsNewlineRuns.ReplaceAllString(content, "\n")
	lines := strings.Split(jsTrim(content), "\n")
	secondLine := ""
	if len(lines) >= 2 {
		secondLine = lines[1]
	}
	secondLineIsDivider := jsDividerProbe.MatchString(secondLine)
	columnCount := gfmColumnCount(table)
	emptyHeader := ""
	if columnCount > 0 && !secondLineIsDivider {
		emptyHeader = "|" + strings.Repeat("     |", columnCount) + "\n|"
		for columnIndex := 0; columnIndex < columnCount; columnIndex++ {
			emptyHeader += " " + gfmBorder(gfmColumnAlignment(table, columnIndex)) + " |"
		}
	}
	captionContent := ""
	if caption := firstDescendant(table, jsTableCaption); caption != nil {
		captionContent = textContent(caption)
	}
	caption := ""
	if captionContent != "" {
		caption = captionContent + "\n\n"
	}
	tableContent := strings.TrimLeftFunc(emptyHeader+content, isJSWhitespace)
	return "\n\n" + caption + tableContent + "\n\n"
}

// --- entry point ---

// convertHTML converts one HTML document fragment to model-facing markdown.
// The returned error is non-nil when the fragment cannot be parsed, which the
// caller reports as an unsafe conversion.
func convertHTML(input string) (string, error) {
	if input == "" {
		return "", nil
	}
	document, err := html.Parse(strings.NewReader(`<x-turndown id="turndown-root">` + input + `</x-turndown>`))
	if err != nil {
		return "", err
	}
	root := findElementByID(document, "turndown-root")
	if root == nil {
		return "", errNoTurndownRoot
	}
	collapseWhitespace(root)
	c := &converter{}
	output := c.process(root, false)
	output = jsLeadingTrim.ReplaceAllString(output, "")
	output = jsTrailingTrim.ReplaceAllString(output, "")
	return output, nil
}

// findElementByID is `document.getElementById`.
func findElementByID(node *html.Node, id string) *html.Node {
	if node.Type == html.ElementNode {
		if value, ok := attribute(node, "id"); ok && value == id {
			return node
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findElementByID(child, id); found != nil {
			return found
		}
	}
	return nil
}
