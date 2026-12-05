// Go-only file: the subset of `mdast-util-from-markdown` + GFM that
// speech_text.go needs. DSH parses reply Markdown with micromark and its GFM
// extensions; Go has no such dependency (go.mod is fixed), so this file parses
// CommonMark blocks (headings, paragraphs, block quotes, lists, code, HTML,
// thematic breaks, link reference definitions) and inlines (code spans,
// escapes, entities, autolinks, inline HTML, links, images, emphasis with the
// delimiter-run rules), plus the GFM constructs that change what is spoken:
// tables, strikethrough, task-list markers, and footnotes. Each node keeps
// the source offsets that `literalRanges` reads. See PARITY.md.

package readaloud

import (
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Node kinds (mdast `type` values).
const (
	nodeRoot               = "root"
	nodeParagraph          = "paragraph"
	nodeHeading            = "heading"
	nodeBlockquote         = "blockquote"
	nodeList               = "list"
	nodeListItem           = "listItem"
	nodeCode               = "code"
	nodeHTML               = "html"
	nodeThematicBreak      = "thematicBreak"
	nodeTable              = "table"
	nodeDefinition         = "definition"
	nodeFootnoteDefinition = "footnoteDefinition"
	nodeText               = "text"
	nodeInlineCode         = "inlineCode"
	nodeBreak              = "break"
	nodeEmphasis           = "emphasis"
	nodeLink               = "link"
	nodeImage              = "image"
	nodeFootnoteReference  = "footnoteReference"
)

// mdNode is one mdast node. Inline emphasis, strong and delete nodes are kept
// as `emphasis` (they read the same); start/end are source byte offsets.
type mdNode struct {
	kind     string
	value    string
	children []*mdNode
	start    int
	end      int

	// inline is the raw inline source of a paragraph or heading, parsed once
	// every definition is known; offs maps each byte of it to the source.
	inline *sourceText
}

// sourceText is text cut from the source with the source offset of every
// byte (offs has one extra entry for the end).
type sourceText struct {
	text string
	offs []int
}

func (s sourceText) slice(from, to int) sourceText {
	return sourceText{text: s.text[from:to], offs: s.offs[from : to+1]}
}

// line is one source line inside its container, with the source offset of
// its first byte.
type line struct {
	text   string
	offset int
}

type document struct {
	definitions map[string]bool
	footnotes   map[string]bool
}

// parseMarkdown parses a document (DSH `fromMarkdown(markdown, { gfm })`).
func parseMarkdown(markdown string) *mdNode {
	doc := &document{definitions: map[string]bool{}, footnotes: map[string]bool{}}
	var lines []line
	start := 0
	for index := 0; index <= len(markdown); index++ {
		if index == len(markdown) || markdown[index] == '\n' || markdown[index] == '\r' {
			lines = append(lines, line{text: markdown[start:index], offset: start})
			if index < len(markdown) && markdown[index] == '\r' && index+1 < len(markdown) && markdown[index+1] == '\n' {
				index++
			}
			start = index + 1
		}
	}
	root := &mdNode{kind: nodeRoot, children: doc.blocks(lines)}
	doc.inlines(root)
	return root
}

// inlines parses the inline content of every paragraph and heading.
func (d *document) inlines(node *mdNode) {
	if node.inline != nil {
		node.children = d.parseInline(*node.inline)
		node.inline = nil
		return
	}
	for _, child := range node.children {
		d.inlines(child)
	}
}

// --- blocks ---

func isBlank(text string) bool { return strings.TrimLeft(text, " \t") == "" }

// indentation is the column of the first non-blank character (tabs to 4).
func indentation(text string) int {
	column := 0
	for _, char := range text {
		switch char {
		case ' ':
			column++
		case '\t':
			column += 4 - column%4
		default:
			return column
		}
	}
	return column
}

// columns is the visual width of an ASCII prefix (tabs to 4).
func columns(prefix string) int {
	column := 0
	for index := 0; index < len(prefix); index++ {
		if prefix[index] == '\t' {
			column += 4 - column%4
		} else {
			column++
		}
	}
	return column
}

// stripColumns removes up to columns of leading indentation.
func stripColumns(l line, columns int) line {
	column, index := 0, 0
	for index < len(l.text) && column < columns {
		switch l.text[index] {
		case ' ':
			column++
		case '\t':
			column += 4 - column%4
		default:
			return line{text: l.text[index:], offset: l.offset + index}
		}
		index++
	}
	return line{text: l.text[index:], offset: l.offset + index}
}

var (
	atxHeading    = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+|$)`)
	thematicBreak = regexp.MustCompile(`^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	fenceOpen     = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})(.*)$")
	setextLine    = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	bulletItem    = regexp.MustCompile(`^( {0,3})([-+*])(?:([ \t]+)(.*)|$)`)
	orderedItem   = regexp.MustCompile(`^( {0,3})([0-9]{1,9})([.)])(?:([ \t]+)(.*)|$)`)
	footnoteDef   = regexp.MustCompile(`^ {0,3}\[\^([^\]\s]+)\]:[ \t]?`)
	definitionRe  = regexp.MustCompile(`^ {0,3}\[((?:[^\]\\]|\\.)+)\]:[ \t]*(?:<[^<>\n]*>|\S+)(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^()]*\)))?[ \t]*$`)
	tableDelimRow = regexp.MustCompile(`^ {0,3}\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	taskMarker    = regexp.MustCompile(`^\[[ xX]\][ \t]+`)
)

// htmlBlockKind is the CommonMark HTML block start condition (1–7) of a
// line, or 0.
var (
	htmlStart1 = regexp.MustCompile(`(?i)^ {0,3}<(?:script|pre|style|textarea)(?:[ \t>]|$)`)
	htmlEnd1   = regexp.MustCompile(`(?i)</(?:script|pre|style|textarea)>`)
	htmlStart6 = regexp.MustCompile(`(?i)^ {0,3}</?(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h1|h2|h3|h4|h5|h6|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?:[ \t>]|/>|$)`)
	htmlStart7 = regexp.MustCompile(`^ {0,3}(?:` + openTag + `|` + closeTag + `)[ \t]*$`)
)

const (
	attribute = `(?:[ \t\n]+[A-Za-z_:][A-Za-z0-9_.:-]*(?:[ \t\n]*=[ \t\n]*(?:[^"'=<>` + "`" + `\x00-\x20]+|'[^']*'|"[^"]*"))?)`
	openTag   = `<[A-Za-z][A-Za-z0-9-]*` + attribute + `*[ \t\n]*/?>`
	closeTag  = `</[A-Za-z][A-Za-z0-9-]*[ \t\n]*>`
)

func htmlBlockKind(text string) int {
	trimmed := strings.TrimLeft(text, " ")
	switch {
	case htmlStart1.MatchString(text):
		return 1
	case strings.HasPrefix(trimmed, "<!--"):
		return 2
	case strings.HasPrefix(trimmed, "<?"):
		return 3
	case strings.HasPrefix(trimmed, "<![CDATA["):
		return 5
	case len(trimmed) > 2 && strings.HasPrefix(trimmed, "<!") && trimmed[2] >= 'A' && trimmed[2] <= 'Z':
		return 4
	case htmlStart6.MatchString(text):
		return 6
	case htmlStart7.MatchString(text):
		return 7
	}
	return 0
}

func htmlBlockEnds(kind int, text string) bool {
	switch kind {
	case 1:
		return htmlEnd1.MatchString(text)
	case 2:
		return strings.Contains(text, "-->")
	case 3:
		return strings.Contains(text, "?>")
	case 4:
		return strings.Contains(text, ">")
	case 5:
		return strings.Contains(text, "]]>")
	}
	return false
}

// listMarker describes a list item start.
type listMarker struct {
	bullet  byte // '-', '+', '*', or the ordered delimiter '.' / ')'
	ordered bool
	start   string
	// width is the content indent in columns; empty is a first line without
	// content.
	width int
	first line
	empty bool
}

func listItemStart(l line) (listMarker, bool) {
	if thematicBreak.MatchString(l.text) {
		return listMarker{}, false
	}
	if match := bulletItem.FindStringSubmatchIndex(l.text); match != nil {
		return markerOf(l, match, l.text[match[4]], false, "")
	}
	if match := orderedItem.FindStringSubmatchIndex(l.text); match != nil {
		return markerOf(l, match, l.text[match[6]], true, l.text[match[4]:match[5]])
	}
	return listMarker{}, false
}

// markerOf reads the width of a list marker match: groups are indent,
// marker (and number), spacing, content.
func markerOf(l line, match []int, bullet byte, ordered bool, start string) (listMarker, bool) {
	markerEnd := match[5]
	spacing, content := 6, 8
	if ordered {
		markerEnd = match[7]
		spacing, content = 8, 10
	}
	marker := listMarker{bullet: bullet, ordered: ordered, start: start}
	if match[spacing] < 0 {
		marker.width = columns(l.text[:markerEnd]) + 1
		marker.empty = true
		marker.first = line{text: "", offset: l.offset + len(l.text)}
		return marker, true
	}
	before := columns(l.text[:markerEnd])
	spaces := columns(l.text[:match[spacing+1]]) - before
	if match[content] == match[content+1] {
		marker.empty = true
		marker.width = before + 1
		marker.first = line{text: "", offset: l.offset + len(l.text)}
		return marker, true
	}
	if spaces > 4 {
		marker.width = before + 1
		marker.first = stripColumns(line{text: l.text[markerEnd:], offset: l.offset + markerEnd}, 1)
		return marker, true
	}
	marker.width = before + spaces
	marker.first = line{text: l.text[match[content]:], offset: l.offset + match[content]}
	return marker, true
}

// interruptsParagraph reports whether a line starts a block that can
// interrupt a paragraph.
func interruptsParagraph(l line) bool {
	if indentation(l.text) >= 4 {
		return false
	}
	if atxHeading.MatchString(l.text) || thematicBreak.MatchString(l.text) || fenceOpen.MatchString(l.text) {
		return true
	}
	if strings.HasPrefix(strings.TrimLeft(l.text, " "), ">") {
		return true
	}
	if kind := htmlBlockKind(l.text); kind >= 1 && kind <= 6 {
		return true
	}
	if marker, ok := listItemStart(l); ok && !marker.empty && (!marker.ordered || marker.start == "1") {
		return true
	}
	return false
}

// startsBlock reports whether a line starts any block other than a
// paragraph continuation (used for lazy continuation).
func startsBlock(l line) bool {
	if interruptsParagraph(l) {
		return true
	}
	_, ok := listItemStart(l)
	return ok
}

func (d *document) blocks(lines []line) []*mdNode {
	var out []*mdNode
	for index := 0; index < len(lines); {
		l := lines[index]
		if isBlank(l.text) {
			index++
			continue
		}
		var node *mdNode
		node, index = d.block(lines, index)
		if node != nil {
			out = append(out, node)
		}
	}
	return out
}

func lineEnd(l line) int { return l.offset + len(l.text) }

func (d *document) block(lines []line, index int) (*mdNode, int) {
	l := lines[index]
	if indentation(l.text) >= 4 {
		last := index
		next := index
		for next < len(lines) && (isBlank(lines[next].text) || indentation(lines[next].text) >= 4) {
			if !isBlank(lines[next].text) {
				last = next
			}
			next++
		}
		var values []string
		for _, code := range lines[index : last+1] {
			values = append(values, stripColumns(code, 4).text)
		}
		return &mdNode{kind: nodeCode, value: strings.Join(values, "\n"), start: l.offset, end: lineEnd(lines[last])}, last + 1
	}
	if strings.HasPrefix(strings.TrimLeft(l.text, " "), ">") {
		return d.blockquote(lines, index)
	}
	if match := fenceOpen.FindStringSubmatch(l.text); match != nil && !(match[2][0] == '`' && strings.Contains(match[3], "`")) {
		fence := match[2]
		indent := len(match[1])
		var values []string
		next := index + 1
		end := lineEnd(l)
		for ; next < len(lines); next++ {
			candidate := lines[next]
			trimmed := strings.TrimRight(candidate.text, " \t")
			if indentation(candidate.text) < 4 {
				run := strings.TrimLeft(trimmed, " ")
				if strings.HasPrefix(run, fence) && strings.Trim(run, fence[:1]) == "" {
					end = lineEnd(candidate)
					next++
					break
				}
			}
			values = append(values, stripColumns(candidate, indent).text)
			end = lineEnd(candidate)
		}
		return &mdNode{kind: nodeCode, value: strings.Join(values, "\n"), start: l.offset, end: end}, next
	}
	if match := atxHeading.FindStringSubmatchIndex(l.text); match != nil {
		content := strings.TrimRight(l.text[match[1]:], " \t")
		closing := regexp.MustCompile(`(?:^|[ \t]+)#+$`).FindStringIndex(content)
		if closing != nil {
			content = content[:closing[0]]
		}
		content = strings.TrimRight(content, " \t")
		source := sourceOf([]line{{text: content, offset: l.offset + match[1]}})
		return &mdNode{kind: nodeHeading, inline: &source}, index + 1
	}
	if thematicBreak.MatchString(l.text) {
		return &mdNode{kind: nodeThematicBreak}, index + 1
	}
	if kind := htmlBlockKind(l.text); kind > 0 {
		next := index
		end := lineEnd(l)
		if kind <= 5 {
			for next < len(lines) {
				end = lineEnd(lines[next])
				if htmlBlockEnds(kind, lines[next].text) {
					next++
					break
				}
				next++
			}
		} else {
			for next < len(lines) && !isBlank(lines[next].text) {
				end = lineEnd(lines[next])
				next++
			}
		}
		return &mdNode{kind: nodeHTML, start: l.offset, end: end}, next
	}
	if marker, ok := listItemStart(l); ok {
		return d.list(lines, index, marker)
	}
	if match := footnoteDef.FindStringSubmatchIndex(l.text); match != nil {
		d.footnotes[normalizeLabel(l.text[match[2]:match[3]])] = true
		first := line{text: l.text[match[1]:], offset: l.offset + match[1]}
		body, next := d.itemLines(lines, index, first, 4)
		return &mdNode{kind: nodeFootnoteDefinition, children: d.blocks(body)}, next
	}
	if index+1 < len(lines) && strings.Contains(l.text, "|") && tableDelimRow.MatchString(lines[index+1].text) &&
		len(tableCells(lines[index+1].text)) == len(tableCells(l.text)) {
		return d.table(lines, index)
	}
	return d.paragraph(lines, index)
}

// tableCells splits a table row on unescaped pipes outside code spans.
func tableCells(text string) []string {
	trimmed := strings.TrimSpace(text)
	trimmed = strings.TrimPrefix(trimmed, "|")
	if strings.HasSuffix(trimmed, "|") && !strings.HasSuffix(trimmed, "\\|") {
		trimmed = trimmed[:len(trimmed)-1]
	}
	var cells []string
	start := 0
	for index := 0; index < len(trimmed); index++ {
		switch trimmed[index] {
		case '\\':
			index++
		case '|':
			cells = append(cells, trimmed[start:index])
			start = index + 1
		}
	}
	return append(cells, trimmed[start:])
}

func (d *document) table(lines []line, index int) (*mdNode, int) {
	table := &mdNode{kind: nodeTable}
	rows := []line{lines[index]}
	next := index + 2
	for next < len(lines) && !isBlank(lines[next].text) && !startsBlock(lines[next]) {
		rows = append(rows, lines[next])
		next++
	}
	// Cells are inline content: their code spans are literal ranges too.
	for _, row := range rows {
		source := sourceOf([]line{row})
		table.children = append(table.children, &mdNode{kind: nodeParagraph, inline: &source})
	}
	return table, next
}

func (d *document) blockquote(lines []line, index int) (*mdNode, int) {
	var inner []line
	next := index
	for next < len(lines) {
		l := lines[next]
		trimmed := stripColumns(l, 3)
		if strings.HasPrefix(trimmed.text, ">") && indentation(l.text) < 4 {
			content := line{text: trimmed.text[1:], offset: trimmed.offset + 1}
			content = stripColumns(content, 1)
			inner = append(inner, content)
			next++
			continue
		}
		if isBlank(l.text) || len(inner) == 0 || isBlank(inner[len(inner)-1].text) || startsBlock(l) || !lazyOpen(inner) {
			break
		}
		inner = append(inner, l)
		next++
	}
	return &mdNode{kind: nodeBlockquote, children: d.blocks(inner)}, next
}

// lazyOpen reports whether the innermost block of a container's lines is a
// paragraph that a lazy continuation line can extend.
func lazyOpen(inner []line) bool {
	last := inner[len(inner)-1]
	if indentation(last.text) >= 4 {
		return false
	}
	if atxHeading.MatchString(last.text) || thematicBreak.MatchString(last.text) || htmlBlockKind(last.text) > 0 {
		return false
	}
	fences := 0
	for _, l := range inner {
		if fenceOpen.MatchString(l.text) {
			fences++
		}
	}
	return fences%2 == 0
}

// itemLines collects the lines of a list item or footnote definition whose
// content starts at first and continues at width columns.
func (d *document) itemLines(lines []line, index int, first line, width int) ([]line, int) {
	body := []line{first}
	next := index + 1
	for next < len(lines) {
		l := lines[next]
		if isBlank(l.text) {
			body = append(body, line{text: "", offset: l.offset})
			next++
			continue
		}
		if indentation(l.text) >= width {
			body = append(body, stripColumns(l, width))
			next++
			continue
		}
		previous := body[len(body)-1]
		if isBlank(previous.text) || startsBlock(l) || !lazyOpen(body) {
			break
		}
		body = append(body, l)
		next++
	}
	// Trailing blank lines belong to the list, not the item.
	for next > index+1 && len(body) > 1 && isBlank(body[len(body)-1].text) {
		body = body[:len(body)-1]
		next--
	}
	return body, next
}

func (d *document) list(lines []line, index int, marker listMarker) (*mdNode, int) {
	list := &mdNode{kind: nodeList}
	next := index
	for next < len(lines) {
		current, ok := listItemStart(lines[next])
		if !ok || current.ordered != marker.ordered || current.bullet != marker.bullet {
			break
		}
		body, after := d.itemLines(lines, next, current.first, current.width)
		if len(body) > 0 {
			if task := taskMarker.FindStringIndex(body[0].text); task != nil {
				body[0] = line{text: body[0].text[task[1]:], offset: body[0].offset + task[1]}
			}
		}
		list.children = append(list.children, &mdNode{kind: nodeListItem, children: d.blocks(body)})
		next = after
		// Blank lines between items keep the list going.
		for next < len(lines) && isBlank(lines[next].text) {
			if next+1 < len(lines) {
				if following, ok := listItemStart(lines[next+1]); ok && following.ordered == marker.ordered && following.bullet == marker.bullet {
					next++
					continue
				}
			}
			break
		}
	}
	return list, next
}

func (d *document) paragraph(lines []line, index int) (*mdNode, int) {
	body := []line{lines[index]}
	next := index + 1
	heading := false
	for next < len(lines) {
		l := lines[next]
		if isBlank(l.text) {
			break
		}
		if setextLine.MatchString(l.text) && !d.onlyDefinitions(body) {
			heading = true
			next++
			break
		}
		if interruptsParagraph(l) {
			break
		}
		body = append(body, l)
		next++
	}
	// Link reference definitions at the start of a paragraph are not text.
	for len(body) > 0 {
		match := definitionRe.FindStringSubmatch(body[0].text)
		if match == nil {
			break
		}
		d.definitions[normalizeLabel(match[1])] = true
		body = body[1:]
	}
	if len(body) == 0 {
		return nil, next
	}
	for position := range body {
		trimmed := strings.TrimLeft(body[position].text, " \t")
		body[position] = line{text: trimmed, offset: body[position].offset + len(body[position].text) - len(trimmed)}
	}
	last := len(body) - 1
	body[last].text = strings.TrimRight(body[last].text, " \t")
	source := sourceOf(body)
	kind := nodeParagraph
	if heading {
		kind = nodeHeading
	}
	return &mdNode{kind: kind, inline: &source}, next
}

func (d *document) onlyDefinitions(body []line) bool {
	for _, l := range body {
		if !definitionRe.MatchString(l.text) {
			return false
		}
	}
	return true
}

// sourceOf joins lines with "\n" and keeps every byte's source offset.
func sourceOf(lines []line) sourceText {
	var text strings.Builder
	var offs []int
	for position, l := range lines {
		if position > 0 {
			text.WriteByte('\n')
			offs = append(offs, lines[position-1].offset+len(lines[position-1].text))
		}
		text.WriteString(l.text)
		for index := range len(l.text) {
			offs = append(offs, l.offset+index)
		}
	}
	end := 0
	if len(lines) > 0 {
		end = lineEnd(lines[len(lines)-1])
	}
	return sourceText{text: text.String(), offs: append(offs, end)}
}

// normalizeLabel is CommonMark label matching: case-folded, whitespace
// collapsed.
func normalizeLabel(label string) string {
	return strings.ToLower(strings.ToUpper(strings.Join(strings.Fields(label), " ")))
}

// --- inlines ---

// token is one inline token before emphasis is resolved: text, a finished
// node, or a delimiter run.
type token struct {
	text string
	node *mdNode

	delimiter byte
	length    int
	original  int
	canOpen   bool
	canClose  bool
	active    bool
	// before and after are the emphasis boundaries emitted before and after
	// the run's remaining characters.
	before int
	after  int
}

func isPunctuation(char rune) bool {
	if char < 0x80 {
		return strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", char)
	}
	return unicode.IsPunct(char) || unicode.IsSymbol(char)
}

func isWhitespace(char rune) bool { return unicode.IsSpace(char) }

var (
	autolinkURI   = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^<>\x00-\x20]*)>`)
	autolinkEmail = regexp.MustCompile(`^<([a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*)>`)
	inlineHTML    = regexp.MustCompile(`^(?:` + openTag + `|` + closeTag + `|<!---->|<!--->|<!--[\s\S]*?-->|<\?[\s\S]*?\?>|<![A-Za-z][^>]*>|<!\[CDATA\[[\s\S]*?\]\]>)`)
	entity        = regexp.MustCompile(`^&(?:#[xX][0-9a-fA-F]{1,6}|#[0-9]{1,7}|[A-Za-z][A-Za-z0-9]{1,31});`)
)

func (d *document) parseInline(source sourceText) []*mdNode {
	text := source.text
	var tokens []*token
	var buffer strings.Builder
	flush := func() {
		if buffer.Len() > 0 {
			tokens = append(tokens, &token{text: buffer.String()})
			buffer.Reset()
		}
	}
	emit := func(node *mdNode) {
		flush()
		tokens = append(tokens, &token{node: node})
	}
	for index := 0; index < len(text); {
		char := text[index]
		switch char {
		case '\\':
			if index+1 < len(text) && text[index+1] == '\n' {
				emit(&mdNode{kind: nodeBreak})
				index += 2
				continue
			}
			if index+1 < len(text) && isPunctuation(rune(text[index+1])) && text[index+1] < 0x80 {
				buffer.WriteByte(text[index+1])
				index += 2
				continue
			}
			buffer.WriteByte('\\')
			index++
			continue
		case '`':
			run := countRun(text, index, '`')
			if end := closingBackticks(text, index+run, run); end >= 0 {
				emit(&mdNode{kind: nodeInlineCode, value: codeValue(text[index+run : end]), start: source.offs[index], end: source.offs[end+run]})
				index = end + run
				continue
			}
			buffer.WriteString(text[index : index+run])
			index += run
			continue
		case '<':
			rest := text[index:]
			if match := autolinkURI.FindStringSubmatch(rest); match != nil {
				emit(&mdNode{kind: nodeLink, children: []*mdNode{{kind: nodeText, value: match[1]}}})
				index += len(match[0])
				continue
			}
			if match := autolinkEmail.FindStringSubmatch(rest); match != nil {
				emit(&mdNode{kind: nodeLink, children: []*mdNode{{kind: nodeText, value: match[1]}}})
				index += len(match[0])
				continue
			}
			if match := inlineHTML.FindString(rest); match != "" {
				emit(&mdNode{kind: nodeHTML, start: source.offs[index], end: source.offs[index+len(match)]})
				index += len(match)
				continue
			}
		case '&':
			if match := entity.FindString(text[index:]); match != "" {
				if decoded := html.UnescapeString(match); decoded != match {
					buffer.WriteString(decoded)
					index += len(match)
					continue
				}
			}
		case '!':
			if index+1 < len(text) && text[index+1] == '[' {
				if _, end, ok := d.link(source, index+1); ok {
					emit(&mdNode{kind: nodeImage})
					index = end
					continue
				}
			}
		case '[':
			if node, end, ok := d.link(source, index); ok {
				emit(node)
				index = end
				continue
			}
		case '*', '_', '~':
			run := countRun(text, index, char)
			if char == '~' && run > 2 {
				buffer.WriteString(text[index : index+run])
				index += run
				continue
			}
			flush()
			before, _ := utf8.DecodeLastRuneInString(text[:index])
			if index == 0 {
				before = '\n'
			}
			after, _ := utf8.DecodeRuneInString(text[index+run:])
			if index+run == len(text) {
				after = '\n'
			}
			left := !isWhitespace(after) && (!isPunctuation(after) || isWhitespace(before) || isPunctuation(before))
			right := !isWhitespace(before) && (!isPunctuation(before) || isWhitespace(after) || isPunctuation(after))
			delimiter := &token{text: text[index : index+run], delimiter: char, length: run, original: run, active: true}
			if char == '_' {
				delimiter.canOpen = left && (!right || isPunctuation(before))
				delimiter.canClose = right && (!left || isPunctuation(after))
			} else {
				delimiter.canOpen, delimiter.canClose = left, right
			}
			tokens = append(tokens, delimiter)
			index += run
			continue
		case '\n':
			current := buffer.String()
			trimmed := strings.TrimRight(current, " ")
			buffer.Reset()
			buffer.WriteString(trimmed)
			if len(current)-len(trimmed) >= 2 {
				emit(&mdNode{kind: nodeBreak})
			} else {
				buffer.WriteByte('\n')
			}
			index++
			continue
		}
		_, size := utf8.DecodeRuneInString(text[index:])
		buffer.WriteString(text[index : index+size])
		index += size
	}
	flush()
	resolveEmphasis(tokens)
	return render(tokens)
}

func countRun(text string, index int, char byte) int {
	run := 0
	for index+run < len(text) && text[index+run] == char {
		run++
	}
	return run
}

// closingBackticks finds a backtick run of exactly run characters at or
// after from, or -1.
func closingBackticks(text string, from, run int) int {
	for index := from; index < len(text); {
		if text[index] != '`' {
			index++
			continue
		}
		length := countRun(text, index, '`')
		if length == run {
			return index
		}
		index += length
	}
	return -1
}

// codeValue is a code span's content: line endings become spaces, and one
// space is stripped from each side when both sides have one and the content
// is not all spaces.
func codeValue(content string) string {
	content = strings.ReplaceAll(content, "\n", " ")
	if len(content) >= 2 && content[0] == ' ' && content[len(content)-1] == ' ' && strings.Trim(content, " ") != "" {
		content = content[1 : len(content)-1]
	}
	return content
}

// closingBracket finds the `]` matching the `[` at open, skipping escapes
// and code spans, or -1.
func closingBracket(text string, open int) int {
	depth := 0
	for index := open; index < len(text); index++ {
		switch text[index] {
		case '\\':
			index++
		case '`':
			run := countRun(text, index, '`')
			if end := closingBackticks(text, index+run, run); end >= 0 {
				index = end + run - 1
			} else {
				index += run - 1
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

var linkTitle = regexp.MustCompile(`^(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\((?:[^()\\]|\\.)*\))`)

// inlineDestination parses `(destination "title")` at index, returning the
// index after `)`.
func inlineDestination(text string, index int) (int, bool) {
	if index >= len(text) || text[index] != '(' {
		return 0, false
	}
	position := skipSpace(text, index+1)
	if position < len(text) && text[position] == '<' {
		end := strings.IndexAny(text[position:], ">\n")
		if end < 0 || text[position+end] != '>' {
			return 0, false
		}
		position += end + 1
	} else {
		depth := 0
		for position < len(text) {
			char := text[position]
			if char == '\\' && position+1 < len(text) {
				position += 2
				continue
			}
			if char == ' ' || char == '\t' || char == '\n' || char < 0x20 {
				break
			}
			if char == '(' {
				depth++
			}
			if char == ')' {
				if depth == 0 {
					break
				}
				depth--
			}
			position++
		}
		if depth != 0 {
			return 0, false
		}
	}
	afterDestination := position
	position = skipSpace(text, position)
	if position > afterDestination {
		if title := linkTitle.FindString(text[position:]); title != "" {
			position = skipSpace(text, position+len(title))
		}
	}
	if position < len(text) && text[position] == ')' {
		return position + 1, true
	}
	return 0, false
}

func skipSpace(text string, index int) int {
	newlines := 0
	for index < len(text) && (text[index] == ' ' || text[index] == '\t' || text[index] == '\n') {
		if text[index] == '\n' {
			newlines++
			if newlines > 1 {
				break
			}
		}
		index++
	}
	return index
}

// link parses a link, reference link, or footnote reference whose `[` is at
// open.
func (d *document) link(source sourceText, open int) (*mdNode, int, bool) {
	text := source.text
	closing := closingBracket(text, open)
	if closing < 0 {
		return nil, 0, false
	}
	label := text[open+1 : closing]
	if strings.HasPrefix(label, "^") && d.footnotes[normalizeLabel(label[1:])] {
		return &mdNode{kind: nodeFootnoteReference}, closing + 1, true
	}
	children := func() []*mdNode { return d.parseInline(source.slice(open+1, closing)) }
	after := closing + 1
	if end, ok := inlineDestination(text, after); ok {
		return &mdNode{kind: nodeLink, children: children()}, end, true
	}
	if after < len(text) && text[after] == '[' {
		if end := closingBracket(text, after); end >= 0 {
			reference := text[after+1 : end]
			if reference == "" {
				if d.definitions[normalizeLabel(label)] {
					return &mdNode{kind: nodeLink, children: children()}, end + 1, true
				}
				return nil, 0, false
			}
			if d.definitions[normalizeLabel(reference)] {
				return &mdNode{kind: nodeLink, children: children()}, end + 1, true
			}
			return nil, 0, false
		}
	}
	if strings.TrimSpace(label) != "" && d.definitions[normalizeLabel(label)] {
		return &mdNode{kind: nodeLink, children: children()}, after, true
	}
	return nil, 0, false
}

// resolveEmphasis pairs delimiter runs (CommonMark "process emphasis"; GFM
// strikethrough pairs runs of one or two tildes of equal length).
func resolveEmphasis(tokens []*token) {
	for closer, candidate := range tokens {
		if candidate.delimiter == 0 || !candidate.canClose {
			continue
		}
		for candidate.length > 0 {
			opener := -1
			for index := closer - 1; index >= 0; index-- {
				previous := tokens[index]
				if previous.delimiter != candidate.delimiter || !previous.active || !previous.canOpen || previous.length == 0 {
					continue
				}
				if candidate.delimiter == '~' {
					if previous.length != candidate.length {
						continue
					}
				} else if (previous.canClose || candidate.canOpen) && (previous.original+candidate.original)%3 == 0 &&
					!(previous.original%3 == 0 && candidate.original%3 == 0) {
					continue
				}
				opener = index
				break
			}
			if opener < 0 {
				break
			}
			open := tokens[opener]
			use := 1
			if candidate.delimiter == '~' {
				use = candidate.length
			} else if open.length >= 2 && candidate.length >= 2 {
				use = 2
			}
			open.length -= use
			candidate.length -= use
			open.after++
			candidate.before++
			for index := opener + 1; index < closer; index++ {
				if tokens[index].delimiter != 0 {
					tokens[index].active = false
				}
			}
			if open.length == 0 {
				open.active = false
			}
		}
		if candidate.length == 0 {
			candidate.active = false
		}
	}
}

// render flattens resolved tokens into mdast children: text runs merge into
// one text node until a node or an emphasis boundary splits them.
func render(tokens []*token) []*mdNode {
	var out []*mdNode
	var buffer strings.Builder
	flush := func() {
		if buffer.Len() > 0 {
			out = append(out, &mdNode{kind: nodeText, value: buffer.String()})
			buffer.Reset()
		}
	}
	boundary := func(count int) {
		for range count {
			flush()
			out = append(out, &mdNode{kind: nodeEmphasis})
		}
	}
	for _, tok := range tokens {
		switch {
		case tok.node != nil:
			flush()
			out = append(out, tok.node)
		case tok.delimiter != 0:
			// A closer's boundaries come before its remaining characters,
			// an opener's after them.
			boundary(tok.before)
			buffer.WriteString(strings.Repeat(string(tok.delimiter), tok.length))
			boundary(tok.after)
		default:
			buffer.WriteString(tok.text)
		}
	}
	flush()
	return out
}
