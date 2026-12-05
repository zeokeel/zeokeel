// Go-only support for DSH packages/credentials/credentials-local/src/index.ts:
// the comment-preserving document edit DSH performs with eemeli `yaml`
// (`parseDocument` → `setIn(['version'], 1)` → `setIn`/`deleteIn` on
// `[section, key]` → `toString()`), reproduced as a text-surgical editor.
//
// yaml.v3 locates the top-level entries, the entries of the `refs`/`records`
// mapping and their value scalars; the editor then splices the text. Lines it
// does not touch stay byte for byte. Every node eemeli would (re)render — a
// replaced ref scalar (keeping its style, anchor, tag and inline comment), a
// new entry, a replaced record, a new section, a flow mapping that changed —
// is rendered with the eemeli stringifier port in internal/eemeliyaml. For a
// document DSH itself wrote, the result is the text DSH would write.

package credentialslocal

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// rootCtx is the document-level stringify context.
func rootCtx() *eemeliyaml.Ctx { return &eemeliyaml.Ctx{Indent: ""} }

// ctxAt is the context of a block map whose items sit at indent columns.
func ctxAt(indent int) *eemeliyaml.Ctx { return &eemeliyaml.Ctx{Indent: strings.Repeat(" ", indent)} }

func stringScalar(value string) *eemeliyaml.Scalar { return &eemeliyaml.Scalar{Value: value} }

// collectionError is eemeli Collection.setIn/deleteIn's failure for a path
// through a non-collection node.
func collectionError(section, key string) error {
	return fmt.Errorf("Expected YAML collection at %s. Remaining path: %s", section, key)
}

// editDocument renders the next document text with one entry of section set
// (value != nil) or deleted (value == nil). text is nil while the file is
// absent.
func editDocument(text *string, section, key string, value eemeliyaml.Node) (string, error) {
	if text == nil {
		root := &eemeliyaml.Map{}
		modelSetVersion(root)
		if err := modelEditSection(root, section, key, value); err != nil {
			return "", err
		}
		return eemeliyaml.StringifyNode(root, rootCtx(), nil, nil) + "\n", nil
	}
	parsed := eemeliyaml.Parse(*text)
	doc := newTextDoc(*text)
	switch {
	case parsed.Root == nil:
		return editEmptyDocument(doc, section, key, value)
	case parsed.Root.Kind != yaml.MappingNode:
		if parsed.Root.Kind == yaml.SequenceNode {
			// YAMLSeq.setIn with a non-index key.
			return "", fmt.Errorf("Expected a valid index, not version.")
		}
		return "", errors.New("Expected a YAML collection as document contents")
	case parsed.Root.Style&yaml.FlowStyle != 0:
		root := eemeliyaml.ToModel(parsed.Root).(*eemeliyaml.Map)
		modelSetVersion(root)
		if err := modelEditSection(root, section, key, value); err != nil {
			return "", err
		}
		start := doc.skipProps(doc.offset(parsed.Root.Line, parsed.Root.Column))
		end := doc.scanFlow(start) + 1
		return ensureFinalNewline(doc.src[:start] + eemeliyaml.StringifyNode(root, rootCtx(), nil, nil) + doc.src[end:]), nil
	}
	return editBlockRoot(doc, parsed.Root, section, key, value)
}

func ensureFinalNewline(text string) string {
	if !strings.HasSuffix(text, "\n") {
		return text + "\n"
	}
	return text
}

// modelSetVersion is `setIn(['version'], 1)` on a model map.
func modelSetVersion(root *eemeliyaml.Map) {
	one := &eemeliyaml.Scalar{Value: float64(documentVersion)}
	if pair := findModelPair(root, "version"); pair != nil {
		if scalar, ok := pair.Value.(*eemeliyaml.Scalar); ok {
			scalar.Value = float64(documentVersion)
		} else {
			pair.Value = one
		}
		return
	}
	root.Items = append(root.Items, &eemeliyaml.Pair{Key: stringScalar("version"), Value: one})
}

// modelEditSection is `setIn([section, key], value)` / `deleteIn([section,
// key])` on a model map.
func modelEditSection(root *eemeliyaml.Map, section, key string, value eemeliyaml.Node) error {
	pair := findModelPair(root, section)
	if pair == nil {
		if value == nil {
			return collectionError(section, key)
		}
		root.Items = append(root.Items, &eemeliyaml.Pair{Key: stringScalar(section), Value: &eemeliyaml.Map{Items: []*eemeliyaml.Pair{{Key: stringScalar(key), Value: value}}}})
		return nil
	}
	m, ok := pair.Value.(*eemeliyaml.Map)
	if !ok {
		if _, isSeq := pair.Value.(*eemeliyaml.Seq); isSeq && value != nil {
			return fmt.Errorf("Expected a valid index, not %s.", key)
		}
		if _, isSeq := pair.Value.(*eemeliyaml.Seq); isSeq {
			return nil
		}
		return collectionError(section, key)
	}
	modelSetKey(m, key, value)
	return nil
}

// modelSetKey is YAMLMap.set (value != nil) or YAMLMap.delete.
func modelSetKey(m *eemeliyaml.Map, key string, value eemeliyaml.Node) {
	for i, item := range m.Items {
		if !pairKeyIs(item, key) {
			continue
		}
		if value == nil {
			m.Items = append(m.Items[:i], m.Items[i+1:]...)
			return
		}
		// For scalars, keep the old node & its comments and anchors.
		if old, ok := item.Value.(*eemeliyaml.Scalar); ok {
			if next, ok := value.(*eemeliyaml.Scalar); ok {
				old.Value = next.Value
				return
			}
		}
		item.Value = value
		return
	}
	if value != nil {
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar(key), Value: value})
	}
}

func findModelPair(m *eemeliyaml.Map, key string) *eemeliyaml.Pair {
	for _, item := range m.Items {
		if pairKeyIs(item, key) {
			return item
		}
	}
	return nil
}

func pairKeyIs(pair *eemeliyaml.Pair, key string) bool {
	scalar, ok := pair.Key.(*eemeliyaml.Scalar)
	if !ok {
		return false
	}
	text, ok := scalar.Value.(string)
	return ok && text == key
}

// textDoc is the source text with line offsets.
type textDoc struct {
	src    string
	lines  []string // real lines, without their '\n'
	starts []int
}

func newTextDoc(src string) *textDoc {
	d := &textDoc{src: src}
	parts := strings.Split(src, "\n")
	if strings.HasSuffix(src, "\n") {
		parts = parts[:len(parts)-1]
	}
	offset := 0
	for _, line := range parts {
		d.lines = append(d.lines, line)
		d.starts = append(d.starts, offset)
		offset += len(line) + 1
	}
	return d
}

// offset converts a yaml.v3 1-based line and rune column to a byte offset.
func (d *textDoc) offset(line, column int) int {
	if line <= 0 || line > len(d.lines) {
		return len(d.src)
	}
	text := d.lines[line-1]
	col := 1
	for i := range text {
		if col == column {
			return d.starts[line-1] + i
		}
		col++
	}
	return d.starts[line-1] + len(text)
}

// lineOf returns the 0-based line holding offset.
func (d *textDoc) lineOf(offset int) int {
	i := sort.Search(len(d.starts), func(i int) bool { return d.starts[i] > offset })
	return max(i-1, 0)
}

// lineEnd is the offset just past line i's content (its '\n' or EOF).
func (d *textDoc) lineEnd(i int) int { return d.starts[i] + len(d.lines[i]) }

// nextLineStart is the offset of line i+1, or EOF.
func (d *textDoc) nextLineStart(i int) int {
	if i+1 < len(d.starts) {
		return d.starts[i+1]
	}
	return len(d.src)
}

func indentOf(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func isBlankLine(line string) bool { return strings.TrimLeft(line, " \t") == "" }

func isCommentLine(line string) bool { return strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") }

// skipProps moves past `&anchor` / `!tag` properties and the whitespace
// after them.
func (d *textDoc) skipProps(p int) int {
	for p < len(d.src) && (d.src[p] == '&' || d.src[p] == '!') {
		for p < len(d.src) && !strings.ContainsRune(" \t\n", rune(d.src[p])) {
			p++
		}
		for p < len(d.src) && strings.ContainsRune(" \t\n", rune(d.src[p])) {
			p++
		}
	}
	return p
}

// scanDoubleQuoted returns the offset of the closing quote.
func (d *textDoc) scanDoubleQuoted(p int) int {
	for i := p + 1; i < len(d.src); i++ {
		switch d.src[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return len(d.src) - 1
}

// scanSingleQuoted returns the offset of the closing quote.
func (d *textDoc) scanSingleQuoted(p int) int {
	for i := p + 1; i < len(d.src); i++ {
		if d.src[i] == '\'' {
			if i+1 < len(d.src) && d.src[i+1] == '\'' {
				i++
				continue
			}
			return i
		}
	}
	return len(d.src) - 1
}

// scanFlow returns the offset of the bracket closing the flow collection
// opened at p.
func (d *textDoc) scanFlow(p int) int {
	depth := 0
	prev := byte(0) // previous non-whitespace byte
	for i := p; i < len(d.src); i++ {
		c := d.src[i]
		switch {
		case (c == '"' || c == '\'') && strings.IndexByte("{[,:?", prev) >= 0:
			if c == '"' {
				i = d.scanDoubleQuoted(i)
			} else {
				i = d.scanSingleQuoted(i)
			}
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n", d.src[i-1]) >= 0):
			for i < len(d.src) && d.src[i] != '\n' {
				i++
			}
			continue
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			depth--
			if depth == 0 {
				return i
			}
		}
		if strings.IndexByte(" \t\n", c) < 0 {
			prev = c
		}
	}
	return len(d.src) - 1
}

// plainSegmentEnd returns the end of a plain scalar's text on one line
// starting at from (before a ` #` comment and trailing blanks) and whether a
// comment ended it.
func (d *textDoc) plainSegmentEnd(from, lineEnd int) (int, bool) {
	segment := d.src[from:lineEnd]
	cut := len(segment)
	comment := false
	for i := 1; i < len(segment); i++ {
		if segment[i] == '#' && (segment[i-1] == ' ' || segment[i-1] == '\t') {
			cut, comment = i, true
			break
		}
	}
	return from + len(strings.TrimRight(segment[:cut], " \t")), comment
}

// plainEnd is the end offset of a block-context plain scalar starting at
// start whose parent block sits at parentIndent.
func (d *textDoc) plainEnd(start, parentIndent int) int {
	line := d.lineOf(start)
	end, comment := d.plainSegmentEnd(start, d.lineEnd(line))
	if comment {
		return end
	}
	for l := line + 1; l < len(d.lines); l++ {
		text := d.lines[l]
		if isBlankLine(text) {
			continue
		}
		if isCommentLine(text) || indentOf(text) <= parentIndent {
			break
		}
		end, comment = d.plainSegmentEnd(d.starts[l]+indentOf(text), d.lineEnd(l))
		if comment {
			break
		}
	}
	return end
}

var blockHeader = regexp.MustCompile(`^[|>]([-+0-9]*)`)

// blockScalarEnd is the end offset of a block scalar whose indicator is at
// start and whose parent block sits at parentIndent.
func (d *textDoc) blockScalarEnd(start, parentIndent int) int {
	header := d.lineOf(start)
	indicators := blockHeader.FindStringSubmatch(d.src[start:d.lineEnd(header)])
	keep, contentIndent := false, -1
	if indicators != nil {
		for _, c := range indicators[1] {
			switch {
			case c == '+':
				keep = true
			case c >= '1' && c <= '9':
				contentIndent = parentIndent + int(c-'0')
			}
		}
	}
	last, lastBlank := header, header
	for l := header + 1; l < len(d.lines); l++ {
		text := d.lines[l]
		if isBlankLine(text) && (contentIndent < 0 || len(text) <= contentIndent) {
			lastBlank = l
			continue
		}
		ind := indentOf(text)
		if contentIndent < 0 {
			if ind <= parentIndent {
				break
			}
			contentIndent = ind
		}
		if ind < contentIndent {
			break
		}
		last, lastBlank = l, l
	}
	if keep {
		last = lastBlank
	}
	return d.lineEnd(last)
}

// keyColonEnd is the offset just past the ':' that ends a block map key.
func (d *textDoc) keyColonEnd(key *yaml.Node) int {
	p := d.skipProps(d.offset(key.Line, key.Column))
	switch {
	case key.Style&yaml.DoubleQuotedStyle != 0:
		p = d.scanDoubleQuoted(p) + 1
	case key.Style&yaml.SingleQuotedStyle != 0:
		p = d.scanSingleQuoted(p) + 1
	default:
		for p < len(d.src) && !(d.src[p] == ':' && (p+1 == len(d.src) || strings.IndexByte(" \t\n", d.src[p+1]) >= 0)) {
			p++
		}
	}
	for p < len(d.src) && d.src[p] != ':' {
		p++
	}
	return min(p+1, len(d.src))
}

// isEmptyNull reports a value that occupies no text (`key:`).
func isEmptyNull(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.Value == "" && node.Style == 0 && node.Anchor == "" && node.Tag == "!!null"
}

// nodeEnd is the end offset of a value's text, or -1 for a value that
// occupies no text.
func (d *textDoc) nodeEnd(node *yaml.Node, parentIndent int) int {
	if node.Kind == yaml.ScalarNode && isEmptyNull(node) {
		return -1
	}
	start := d.skipProps(d.offset(node.Line, node.Column))
	switch node.Kind {
	case yaml.AliasNode:
		return min(start+1+len(node.Value), len(d.src))
	case yaml.ScalarNode:
		switch {
		case node.Style&yaml.DoubleQuotedStyle != 0:
			return d.scanDoubleQuoted(start) + 1
		case node.Style&yaml.SingleQuotedStyle != 0:
			return d.scanSingleQuoted(start) + 1
		case node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
			return d.blockScalarEnd(start, parentIndent)
		}
		return d.plainEnd(start, parentIndent)
	}
	if node.Style&yaml.FlowStyle != 0 {
		return d.scanFlow(start) + 1
	}
	if len(node.Content) == 0 {
		return start
	}
	if node.Kind == yaml.MappingNode {
		key := node.Content[len(node.Content)-2]
		end := d.nodeEnd(node.Content[len(node.Content)-1], key.Column-1)
		if end < 0 {
			end = d.keyColonEnd(key)
		}
		return end
	}
	item := node.Content[len(node.Content)-1]
	end := d.nodeEnd(item, node.Column-1)
	if end < 0 {
		line := max(item.Line-1, 0)
		end, _ = d.plainSegmentEnd(d.starts[line], d.lineEnd(line))
	}
	return end
}

// mapEntry is one entry of a block mapping.
type mapEntry struct {
	key, value *yaml.Node
	indent     int
	keyLine    int
	keyOffset  int
	// valueEnd is the end of the value text (a scalar's own end); endLine is
	// the entry's last line, including trailing comments indented into a
	// block collection value (eemeli attaches those to the nested node).
	valueEnd int
	endLine  int
}

func (d *textDoc) blockEntries(m *yaml.Node) []mapEntry {
	var entries []mapEntry
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, value := m.Content[i], m.Content[i+1]
		e := mapEntry{key: key, value: value, indent: key.Column - 1, keyLine: key.Line - 1, keyOffset: d.offset(key.Line, key.Column)}
		e.valueEnd = d.nodeEnd(value, e.indent)
		if e.valueEnd < 0 {
			e.valueEnd = d.keyColonEnd(key)
		}
		e.endLine = d.lineOf(max(e.valueEnd-1, e.keyOffset))
		if (value.Kind == yaml.MappingNode || value.Kind == yaml.SequenceNode) && value.Style&yaml.FlowStyle == 0 && len(value.Content) > 0 {
			nested := max(value.Content[0].Column-1, e.indent+1)
			if value.Kind == yaml.SequenceNode {
				nested = max(value.Column-1, e.indent+1)
			}
			for l := e.endLine + 1; l < len(d.lines); l++ {
				if !isCommentLine(d.lines[l]) || indentOf(d.lines[l]) < nested {
					break
				}
				e.endLine = l
			}
		}
		entries = append(entries, e)
	}
	return entries
}

func findEntry(entries []mapEntry, key string) int {
	for i, e := range entries {
		if e.key.Kind != yaml.ScalarNode {
			continue
		}
		if text, ok := eemeliyaml.ResolveScalar(e.key).(string); ok && text == key {
			return i
		}
	}
	return -1
}

// textEdit replaces src[from:to] with text.
type textEdit struct {
	from, to int
	text     string
	seq      int
}

func applyEdits(src string, edits []textEdit) string {
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].from != edits[j].from {
			return edits[i].from > edits[j].from
		}
		return edits[i].seq > edits[j].seq
	})
	for _, e := range edits {
		src = src[:e.from] + e.text + src[e.to:]
	}
	return src
}

var inlineComment = regexp.MustCompile(`^[ \t]+#(.*)$`)

// scalarComment returns the inline comment after a scalar ending at end (or
// in a block scalar's header) and the offset where it ends.
func (d *textDoc) scalarComment(node *yaml.Node, start, end int) (string, bool, int) {
	if node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		header := d.lineOf(start)
		text := d.src[start:d.lineEnd(header)]
		if loc := blockHeader.FindStringIndex(text); loc != nil {
			if match := inlineComment.FindStringSubmatch(text[loc[1]:]); match != nil {
				return match[1], true, end
			}
		}
		return "", false, end
	}
	line := d.lineOf(max(end-1, start))
	if match := inlineComment.FindStringSubmatch(d.src[end:d.lineEnd(line)]); match != nil {
		return match[1], true, d.lineEnd(line)
	}
	return "", false, end
}

// editBlockRoot edits a document whose root is a block mapping.
func editBlockRoot(d *textDoc, root *yaml.Node, section, key string, value eemeliyaml.Node) (string, error) {
	rootEntries := d.blockEntries(root)
	var edits []textEdit
	seq := 0
	add := func(from, to int, text string) {
		edits = append(edits, textEdit{from: from, to: to, text: text, seq: seq})
		seq++
	}
	var appends []*eemeliyaml.Pair
	if findEntry(rootEntries, "version") < 0 {
		appends = append(appends, &eemeliyaml.Pair{Key: stringScalar("version"), Value: &eemeliyaml.Scalar{Value: float64(documentVersion)}})
	}
	if s := findEntry(rootEntries, section); s < 0 {
		if value == nil {
			return "", collectionError(section, key)
		}
		appends = append(appends, &eemeliyaml.Pair{Key: stringScalar(section), Value: &eemeliyaml.Map{Items: []*eemeliyaml.Pair{{Key: stringScalar(key), Value: value}}}})
	} else if err := editSection(d, rootEntries[s], section, key, value, add); err != nil {
		return "", err
	}
	if len(appends) > 0 {
		last := rootEntries[len(rootEntries)-1]
		indent := rootEntries[0].indent
		var b strings.Builder
		for _, pair := range appends {
			b.WriteString("\n" + strings.Repeat(" ", indent) + eemeliyaml.StringifyPair(pair, ctxAt(indent), nil))
		}
		at := d.lineEnd(last.endLine)
		add(at, at, b.String())
	}
	return ensureFinalNewline(applyEdits(d.src, edits)), nil
}

// editSection edits one entry inside the section held by entry sec.
func editSection(d *textDoc, sec mapEntry, section, key string, value eemeliyaml.Node, add func(from, to int, text string)) error {
	node := sec.value
	if node.Kind != yaml.MappingNode {
		if node.Kind == yaml.SequenceNode {
			if value != nil {
				return fmt.Errorf("Expected a valid index, not %s.", key)
			}
			return nil
		}
		return collectionError(section, key)
	}
	if node.Style&yaml.FlowStyle != 0 {
		model := eemeliyaml.ToModel(node).(*eemeliyaml.Map)
		modelSetKey(model, key, value)
		pair := &eemeliyaml.Pair{Key: eemeliyaml.ToModel(sec.key), Value: model}
		add(sec.keyOffset, sec.valueEnd, eemeliyaml.StringifyPair(pair, ctxAt(sec.indent), nil))
		return nil
	}
	entries := d.blockEntries(node)
	i := findEntry(entries, key)
	switch {
	case value == nil && i < 0:
		return nil
	case value == nil:
		e := entries[i]
		if len(entries) == 1 {
			// The emptied section renders as a flow mapping; the comment
			// block above its first entry goes with the entry.
			colon := d.keyColonEnd(sec.key)
			rest := d.src[colon:d.lineEnd(sec.keyLine)]
			replacement := " {}"
			if props := leadingProps(rest); props != "" {
				replacement = " " + props + " {}"
			}
			if match := inlineComment.FindStringSubmatch(rest); match != nil {
				replacement += " #" + match[1]
			} else if idx := strings.Index(rest, " #"); idx >= 0 {
				replacement += rest[idx:]
			}
			add(colon, d.lineEnd(sec.keyLine), replacement)
			add(d.nextLineStart(sec.keyLine), d.nextLineStart(e.endLine), "")
			return nil
		}
		leadStart := sec.keyLine + 1
		if i > 0 {
			leadStart = entries[i-1].endLine + 1
		}
		from, to := d.starts[leadStart], d.nextLineStart(e.endLine)
		if e.endLine == len(d.lines)-1 && !strings.HasSuffix(d.src, "\n") {
			from--
		}
		add(from, to, "")
		return nil
	case i >= 0:
		e := entries[i]
		pair := &eemeliyaml.Pair{Key: eemeliyaml.ToModel(e.key)}
		to := d.lineEnd(e.endLine)
		if old, ok := eemeliyaml.ToModel(e.value).(*eemeliyaml.Scalar); ok {
			if next, ok := value.(*eemeliyaml.Scalar); ok {
				// eemeli keeps the old scalar node: its style, anchor, tag,
				// and inline comment survive; only the value changes.
				start := d.skipProps(d.offset(e.value.Line, e.value.Column))
				old.Comment, old.HasComment, to = d.scalarComment(e.value, start, e.valueEnd)
				old.Value = next.Value
				pair.Value = old
			} else {
				pair.Value = value
				to = e.valueEnd
				if _, _, end := d.scalarComment(e.value, d.skipProps(d.offset(e.value.Line, e.value.Column)), e.valueEnd); end > to {
					to = end
				}
			}
		} else {
			pair.Value = value
			if e.value.Kind == yaml.AliasNode {
				to = e.valueEnd
			}
		}
		add(e.keyOffset, to, eemeliyaml.StringifyPair(pair, ctxAt(e.indent), nil))
		return nil
	}
	last := entries[len(entries)-1]
	indent := entries[0].indent
	pair := &eemeliyaml.Pair{Key: stringScalar(key), Value: value}
	at := d.lineEnd(last.endLine)
	add(at, at, "\n"+strings.Repeat(" ", indent)+eemeliyaml.StringifyPair(pair, ctxAt(indent), nil))
	return nil
}

var propsPattern = regexp.MustCompile(`^[ \t]*((?:[&!][^ \t\n]*[ \t]*)+)`)

func leadingProps(rest string) string {
	if match := propsPattern.FindStringSubmatch(rest); match != nil {
		return strings.TrimRight(match[1], " \t")
	}
	return ""
}

// editEmptyDocument edits a document with no content (empty, or comments
// only): eemeli creates the root map and renders the document comment block
// above it.
func editEmptyDocument(d *textDoc, section, key string, value eemeliyaml.Node) (string, error) {
	root := &eemeliyaml.Map{}
	modelSetVersion(root)
	if err := modelEditSection(root, section, key, value); err != nil {
		return "", err
	}
	var lines []string
	docStart, docEnd := false, false
	var directives []string
	for _, line := range d.lines {
		switch {
		case strings.HasPrefix(line, "%"):
			directives = append(directives, line)
		case line == "---" || strings.HasPrefix(line, "--- "):
			docStart = true
		case line == "..." || strings.HasPrefix(line, "... "):
			docEnd = true
		}
	}
	if len(directives) > 0 || docStart {
		lines = append(lines, directives...)
		lines = append(lines, "---")
	}
	if comment := preludeComment(d.lines); comment != "" {
		if len(lines) != 1 {
			lines = append([]string{""}, lines...)
		}
		lines = append([]string{renderCommentBlock(comment)}, lines...)
	}
	lines = append(lines, eemeliyaml.StringifyNode(root, rootCtx(), nil, nil))
	if docEnd {
		lines = append(lines, "...")
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// preludeComment is eemeli parsePrelude's comment over a document's lines.
func preludeComment(lines []string) string {
	comment := ""
	atComment, afterEmptyLine := false, false
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "#") {
			body := trimmed[1:]
			if body == "" {
				body = " "
			}
			switch {
			case comment == "":
			case afterEmptyLine:
				comment += "\n\n"
			default:
				comment += "\n"
			}
			comment += body
			atComment, afterEmptyLine = true, false
			continue
		}
		if strings.HasPrefix(trimmed, "%") || trimmed == "---" || trimmed == "..." {
			atComment = false
			continue
		}
		// The line's own newline ends a comment; an empty line after it
		// separates comment blocks.
		if !atComment {
			afterEmptyLine = true
		}
		atComment = false
	}
	return comment
}

// renderCommentBlock is eemeli stringifyComment + indentComment(_, ”).
func renderCommentBlock(comment string) string {
	if strings.Trim(comment, "\n") == "" {
		return comment[1:]
	}
	lines := strings.Split(comment, "\n")
	for i, line := range lines {
		lines[i] = eemeliyaml.CommentString(line)
	}
	return strings.Join(lines, "\n")
}

// valueToModel is eemeli createNode for an admitted JSON value. Go maps have
// no key order and are written in sorted key order (array-index keys first,
// as JavaScript orders them); an *OrderedObject keeps its field order.
func valueToModel(value any) eemeliyaml.Node {
	switch v := value.(type) {
	case nil:
		return &eemeliyaml.Scalar{Value: nil}
	case string:
		return &eemeliyaml.Scalar{Value: v}
	case bool:
		return &eemeliyaml.Scalar{Value: v}
	case float64:
		return &eemeliyaml.Scalar{Value: v}
	case float32:
		return &eemeliyaml.Scalar{Value: float64(v)}
	case *credentials.OrderedObject:
		if v == nil {
			return &eemeliyaml.Scalar{Value: nil}
		}
		return orderedToModel(v.Fields)
	case credentials.OrderedObject:
		return orderedToModel(v.Fields)
	}
	if n, ok := integerValue(value); ok {
		return &eemeliyaml.Scalar{Value: n}
	}
	if f, ok := jsonNumberFloat(value); ok {
		return &eemeliyaml.Scalar{Value: f}
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return &eemeliyaml.Scalar{Value: nil}
		}
		return valueToModel(rv.Elem().Interface())
	case reflect.Map:
		keys := make([]string, 0, rv.Len())
		values := map[string]any{}
		for _, k := range rv.MapKeys() {
			keys = append(keys, k.String())
			values[k.String()] = rv.MapIndex(k).Interface()
		}
		sort.Strings(keys)
		fields := make([]credentials.OrderedField, len(keys))
		for i, k := range keys {
			fields[i] = credentials.OrderedField{Key: k, Value: values[k]}
		}
		return orderedToModel(fields)
	case reflect.Slice, reflect.Array:
		seq := &eemeliyaml.Seq{}
		for i := range rv.Len() {
			seq.Items = append(seq.Items, valueToModel(rv.Index(i).Interface()))
		}
		return seq
	}
	return &eemeliyaml.Scalar{Value: fmt.Sprint(value)}
}

func orderedToModel(fields []credentials.OrderedField) *eemeliyaml.Map {
	object := eemeliyaml.NewJSObject()
	for _, field := range fields {
		object.Set(field.Key, field.Value)
	}
	m := &eemeliyaml.Map{}
	for _, k := range object.OwnKeys() {
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar(k), Value: valueToModel(object.Values[k])})
	}
	return m
}

// integerValue returns a Go integer as an exact bigint.
func integerValue(value any) (*big.Int, bool) {
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return big.NewInt(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return new(big.Int).SetUint64(rv.Uint()), true
	}
	return nil, false
}

// jsonNumberFloat handles json.Number (and any other string-kinded number
// type exposing Float64).
func jsonNumberFloat(value any) (float64, bool) {
	type float64er interface{ Float64() (float64, error) }
	number, ok := value.(float64er)
	if !ok {
		return 0, false
	}
	if text, isString := value.(fmt.Stringer); isString {
		if n, ok := new(big.Int).SetString(text.String(), 10); ok {
			f, _ := new(big.Float).SetInt(n).Float64()
			if math.Abs(f) <= eemeliyaml.MaxSafeInteger {
				return f, true
			}
		}
	}
	f, err := number.Float64()
	return f, err == nil
}

// recordToModel renders a record the way DSH's object literal is written:
// kind, then key and env for an api-key record, payload for a grant.
func recordToModel(record *credentials.CredentialRecord) eemeliyaml.Node {
	m := &eemeliyaml.Map{Items: []*eemeliyaml.Pair{{Key: stringScalar("kind"), Value: stringScalar(record.Kind)}}}
	if record.Kind == credentials.KindGrant {
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar("payload"), Value: valueToModel(record.Payload)})
		return m
	}
	if record.Key != "" {
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar("key"), Value: stringScalar(record.Key)})
	}
	if record.Env != nil {
		fields := make([]credentials.OrderedField, 0, len(record.Env))
		for name, value := range record.Env {
			fields = append(fields, credentials.OrderedField{Key: name, Value: value})
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar("env"), Value: orderedToModel(fields)})
	}
	if record.Kind != credentials.KindAPIKey && record.Payload != nil {
		m.Items = append(m.Items, &eemeliyaml.Pair{Key: stringScalar("payload"), Value: valueToModel(record.Payload)})
	}
	return m
}
