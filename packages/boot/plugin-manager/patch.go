// Port of DSH packages/boot/plugin-manager/src/patch.ts.
//
// Comment-preserving profile plugin enablement edits and the entry flattening
// they compare against. The document handling mirrors what eemeli `yaml` does
// for DSH (`parseDocument` → sequence edits → `String(document)`):
//
//   - a block-style patch keeps every item's text, its leading comment run,
//     the file header and the trailing comment byte for byte unless the edit
//     touches them;
//   - a flow-style patch (`[]`, or what DSH writes after one edit) is rendered
//     from the parsed model, as eemeli renders flow collections.

package pluginmanager

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// errNotSequence is DSH's refusal of a patch whose contents is not a sequence.
var errNotSequence = errors.New("Profile patch must be a YAML sequence")

// patchItem is one top-level item of the patch sequence.
type patchItem struct {
	// leading is the verbatim run of blank and column-0 comment lines above
	// the item; comments are its comment lines (eemeli `commentBefore`), and
	// blank records a blank line in the run.
	leading  string
	comments []string
	blank    bool
	// leadingDirty re-renders the run from blank and comments.
	leadingDirty bool
	// body is the verbatim item text (from its `-` line) for a block patch.
	body string
	// dashLine is the item's `-` line index in the source (0-based).
	dashLine int
	// node is the parsed sequence item.
	node *yaml.Node
	// dirty renders the item from node (flow patches, and added items).
	dirty bool
}

// patchDocument is one parsed profile patch.
type patchDocument struct {
	// prelude is the verbatim text above the first item (the file header).
	prelude string
	items   []*patchItem
	// trailer is the verbatim text below the last item; trailerComments are
	// its comment lines (eemeli `Document.comment`).
	trailer         string
	trailerComments []string
	trailerDirty    bool
	// flow marks a flow root (`[]`): every item renders, none is verbatim.
	flow bool
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func isBlank(line string) bool      { return strings.TrimSpace(line) == "" }
func isTopComment(line string) bool { return strings.HasPrefix(line, "#") }

func commentLines(lines []string) []string {
	var out []string
	for _, line := range lines {
		if isTopComment(line) {
			out = append(out, strings.TrimRight(line, " \t\r\n"))
		}
	}
	return out
}

// parsePatchDocument parses the patch text and locates its top-level items.
func parsePatchDocument(text string) (*patchDocument, error) {
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errNotSequence
		}
		return nil, err
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("Source contains multiple documents; please use YAML.parseAllDocuments()")
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.SequenceNode {
		return nil, errNotSequence
	}
	root := document.Content[0]
	lines := splitLines(text)
	doc := &patchDocument{}
	if root.Style&yaml.FlowStyle != 0 {
		doc.flow = true
		start := root.Line - 1
		if start > len(lines) {
			start = len(lines)
		}
		doc.prelude = strings.Join(lines[:start], "")
		for _, node := range root.Content {
			doc.items = append(doc.items, &patchItem{node: node, dirty: true})
		}
		end := start + 1
		open, close := 0, 0
		for end <= len(lines) && end-1 < len(lines) {
			window := strings.Join(lines[start:end], "")
			open, close = strings.Count(window, "["), strings.Count(window, "]")
			if open > 0 && open <= close {
				break
			}
			end++
		}
		if end > len(lines) {
			end = len(lines)
		}
		rest := lines[end:]
		doc.trailer = strings.Join(rest, "")
		doc.trailerComments = commentLines(rest)
		return doc, nil
	}
	indent := root.Column - 1
	dash := make([]int, len(root.Content))
	for k, node := range root.Content {
		line := node.Line - 1
		for line > 0 && !isDashLine(lines[line], indent) {
			line--
		}
		dash[k] = line
	}
	// leadStart[k] is the first line of item k's leading run.
	leadStart := make([]int, len(root.Content))
	for k := range root.Content {
		start := dash[k]
		floor := 0
		if k > 0 {
			floor = dash[k-1] + 1
		}
		for start > floor && (isBlank(lines[start-1]) || isTopComment(lines[start-1])) {
			start--
		}
		leadStart[k] = start
	}
	// The first item's leading run is the file header (eemeli attaches it to
	// the sequence or the document, never to the item).
	if len(root.Content) > 0 {
		leadStart[0] = dash[0]
		doc.prelude = strings.Join(lines[:dash[0]], "")
	}
	end := len(lines)
	for end > 0 && len(root.Content) > 0 && end-1 > dash[len(dash)-1] && (isBlank(lines[end-1]) || isTopComment(lines[end-1])) {
		end--
	}
	last := len(root.Content) - 1
	for k, node := range root.Content {
		bodyEnd := end
		if k < last {
			bodyEnd = leadStart[k+1]
		}
		lead := lines[leadStart[k]:dash[k]]
		item := &patchItem{
			leading:  strings.Join(lead, ""),
			comments: commentLines(lead),
			body:     strings.Join(lines[dash[k]:bodyEnd], ""),
			dashLine: dash[k],
			node:     node,
		}
		for _, line := range lead {
			if isBlank(line) {
				item.blank = true
			}
		}
		if !strings.HasSuffix(item.body, "\n") {
			item.body += "\n"
		}
		doc.items = append(doc.items, item)
	}
	rest := lines[end:]
	doc.trailer = strings.Join(rest, "")
	doc.trailerComments = commentLines(rest)
	return doc, nil
}

func isDashLine(line string, indent int) bool {
	if len(line) <= indent || strings.TrimSpace(line[:indent]) != "" {
		return false
	}
	rest := line[indent:]
	return rest == "-\n" || rest == "-" || strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "-\t") || strings.HasPrefix(rest, "-\r")
}

// String renders the document: verbatim text for a block patch, the parsed
// model for a flow patch.
func (d *patchDocument) String() string {
	var out strings.Builder
	out.WriteString(d.prelude)
	switch {
	case len(d.items) == 0:
		out.WriteString("[]\n")
	case d.flow:
		rendered := make([]string, 0, len(d.items))
		for _, item := range d.items {
			rendered = append(rendered, renderFlow(item.node))
		}
		out.WriteString("[ " + strings.Join(rendered, ", ") + " ]\n")
	default:
		for _, item := range d.items {
			if item.leadingDirty {
				if item.blank {
					out.WriteString("\n")
				}
				for _, comment := range item.comments {
					out.WriteString(comment + "\n")
				}
			} else {
				out.WriteString(item.leading)
			}
			if item.dirty {
				out.WriteString(renderBlockItem(item.node))
			} else {
				out.WriteString(item.body)
			}
		}
	}
	if d.trailerDirty || (len(d.items) == 0 && len(d.trailerComments) > 0) {
		if len(d.trailerComments) > 0 {
			out.WriteString("\n" + strings.Join(d.trailerComments, "\n") + "\n")
		}
	} else {
		out.WriteString(d.trailer)
	}
	return out.String()
}

// deleteItem is DSH deleteItem: delete one top-level item; the comment above
// it moves above the item that takes its place, stays above an emptied list,
// or follows the items that remain.
func (d *patchDocument) deleteItem(index int) {
	item := d.items[index]
	d.items = append(d.items[:index:index], d.items[index+1:]...)
	if len(item.comments) == 0 {
		return
	}
	if index < len(d.items) {
		next := d.items[index]
		next.comments = append(append([]string(nil), item.comments...), next.comments...)
		next.leadingDirty = true
		return
	}
	if len(d.items) == 0 {
		// eemeli replaces the sequence's commentBefore: the header becomes the
		// deleted item's comment run.
		d.prelude = strings.Join(item.comments, "\n") + "\n"
		return
	}
	d.trailerComments = append(append([]string(nil), item.comments...), d.trailerComments...)
	d.trailerDirty = true
}

// findLast is DSH's `items.findLast`: the last override targeting id, with no
// `insert`, whose `name` is absent or equal to name.
func (d *patchDocument) findLast(id, name string) int {
	found := -1
	for index, item := range d.items {
		mapping := mappingOf(item.node)
		if mapping == nil || mappingHasKey(mapping, "insert") {
			continue
		}
		if stringOf(mappingGet(mapping, "id")) != id {
			continue
		}
		if expected := mappingGet(mapping, "name"); expected != nil && stringOf(expected) != name {
			continue
		}
		found = index
	}
	return found
}

// onlySwitch is DSH's `onlySwitch`: an override carrying nothing but plain
// `id` and `disabled` scalars, with no anchors that removing it would strand.
func (item *patchItem) onlySwitch() bool {
	mapping := mappingOf(item.node)
	if mapping == nil || item.node.Anchor != "" {
		return false
	}
	for pair := 0; pair+1 < len(mapping.Content); pair += 2 {
		key, value := mapping.Content[pair], mapping.Content[pair+1]
		if key.Kind != yaml.ScalarNode || value.Kind != yaml.ScalarNode {
			return false
		}
		if key.Anchor != "" || value.Anchor != "" {
			return false
		}
		if key.Value != "id" && key.Value != "disabled" {
			return false
		}
	}
	return true
}

// disabledValue reads the item's own literal `disabled` value.
func (item *patchItem) disabledValue() (*bool, bool) {
	mapping := mappingOf(item.node)
	if mapping == nil {
		return nil, false
	}
	value := mappingGet(mapping, "disabled")
	if value == nil || value.Kind != yaml.ScalarNode || value.Anchor != "" {
		return nil, false
	}
	switch value.Value {
	case "true":
		return ptr(true), true
	case "false":
		return ptr(false), true
	}
	return nil, false
}

// setDisabled writes the item's literal `disabled` value, keeping the item's
// text and comments for a block patch.
func (d *patchDocument) setDisabled(index int, disabled bool) error {
	item := d.items[index]
	mapping := mappingOf(item.node)
	if mapping == nil {
		return fmt.Errorf("Profile patch item is not a mapping")
	}
	wanted := "false"
	if disabled {
		wanted = "true"
	}
	if value := mappingGet(mapping, "disabled"); value != nil {
		if err := replaceValue(&item.body, item.dashLine, value, wanted); err != nil {
			return err
		}
		value.Value = wanted
		value.Tag = "!!bool"
		value.Style = 0
		return nil
	}
	// Append the switch after the item's existing keys, at their indentation.
	pair := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "disabled"}
	value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: wanted}
	mapping.Content = append(mapping.Content, pair, value)
	indent := 2
	if len(mapping.Content) > 2 {
		first := mapping.Content[0]
		if first.Column > 1 {
			indent = first.Column - 1
		}
	}
	body := strings.TrimSuffix(item.body, "\n")
	body += "\n" + strings.Repeat(" ", indent) + "disabled: " + wanted + "\n"
	item.body = body
	return nil
}

// appendSwitch adds the plain `{ id, disabled }` override DSH appends when the
// profile has no override for the entry.
func (d *patchDocument) appendSwitch(id string, disabled bool) {
	wanted := "false"
	if disabled {
		wanted = "true"
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "id"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: id},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "disabled"},
		{Kind: yaml.ScalarNode, Tag: "!!bool", Value: wanted},
	}}
	d.items = append(d.items, &patchItem{node: node, dirty: true})
}

// writePluginEnabled replaces the last matching override or appends one after
// existing insertions (DSH writePluginEnabled).
func (m *PluginManager) writePluginEnabled(id, name string, enabled bool) error {
	return WritePluginEnabled(m.profile, id, name, enabled)
}

// WritePluginEnabled persists one entry's desired enablement into a profile's
// patch file (DSH writePluginEnabled) for callers without a live manager: the
// CLI's `plugin enable`/`plugin disable` edits the same profile layer the
// client writes through the plugin manager.
func WritePluginEnabled(profile *appboot.ProfileContext, id, name string, enabled bool) error {
	filename := profile.PatchPath
	text, err := os.ReadFile(filename)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		text = []byte("[]\n")
	}
	document, err := parsePatchDocument(string(text))
	if err != nil {
		return err
	}
	patches, err := appboot.LoadOptionalPatches(binName, filename)
	if err != nil {
		return err
	}
	bundlePatches, err := appboot.ReadBundlePatches(binName, profile, nil)
	if err != nil {
		return err
	}
	implied := func(skip int) bool {
		// DSH composes one layer of the bundle patches followed by every
		// profile patch except the item under test.
		remaining := make([]include.PatchOptions, 0, len(bundlePatches)+len(patches))
		remaining = append(remaining, bundlePatches...)
		for index, patch := range patches {
			if index != skip {
				remaining = append(remaining, patch)
			}
		}
		rows := flattenRows(appboot.ComposeEntries([][]include.PatchOptions{remaining}, nil))
		var row *loader.EntryOptions
		for index := range rows {
			if rows[index].ID() == id {
				row = &rows[index]
			}
		}
		if row == nil {
			return false
		}
		disabled, _ := (*row)["disabled"].(bool)
		return disabled == !enabled
	}
	index := document.findLast(id, name)
	switch {
	case index >= 0 && document.items[index].onlySwitch() && implied(index):
		document.deleteItem(index)
	case index >= 0:
		if current, ok := document.items[index].disabledValue(); ok && *current == !enabled {
			return nil
		}
		if err := document.setDisabled(index, !enabled); err != nil {
			return err
		}
	default:
		if implied(len(document.items)) {
			return nil
		}
		document.appendSwitch(id, !enabled)
	}
	return atomicwrite.WriteFileAtomic(filename, []byte(document.String()), atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
}

// WritePluginConfig sets or clears one entry's `config` override in a
// profile's patch file. A JSON null removes the override (and the item, once
// nothing else is left of it); any other value replaces the existing `config`
// key or adds one to the item that already targets the entry, so the file keeps
// one override per row. Comments above the item survive; the edited item itself
// is re-rendered from its model (the same trade the enablement edit makes).
//
// DSH has no CLI for this: its client sends the same kind of patch through the
// plugin manager, and reusable config overrides in a profile layer are what
// both write.
func WritePluginConfig(profile *appboot.ProfileContext, id, name string, config any) error {
	filename := profile.PatchPath
	text, err := os.ReadFile(filename)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		text = []byte("[]\n")
	}
	document, err := parsePatchDocument(string(text))
	if err != nil {
		return err
	}
	index := document.findLast(id, name)
	if config == nil {
		if index < 0 {
			return nil
		}
		item := document.items[index]
		mapping := mappingOf(item.node)
		if mapping == nil || mappingGet(mapping, "config") == nil {
			return nil
		}
		kept := make([]*yaml.Node, 0, len(mapping.Content))
		for pair := 0; pair+1 < len(mapping.Content); pair += 2 {
			if stringOf(mapping.Content[pair]) == "config" {
				continue
			}
			kept = append(kept, mapping.Content[pair], mapping.Content[pair+1])
		}
		mapping.Content = kept
		// An item carrying nothing but the id no longer says anything.
		if len(kept) == 2 && stringOf(mapping.Content[0]) == "id" {
			document.deleteItem(index)
		} else {
			item.dirty = true
		}
		return atomicwrite.WriteFileAtomic(filename, []byte(document.String()), atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
	}
	node, err := yamlNodeOf(config)
	if err != nil {
		return err
	}
	if index >= 0 {
		item := document.items[index]
		mapping := mappingOf(item.node)
		if mapping == nil {
			return fmt.Errorf("Profile patch item is not a mapping")
		}
		replaced := false
		for pair := 0; pair+1 < len(mapping.Content); pair += 2 {
			if stringOf(mapping.Content[pair]) == "config" {
				mapping.Content[pair+1] = node
				replaced = true
				break
			}
		}
		if !replaced {
			mapping.Content = append(mapping.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "config"}, node)
		}
		item.dirty = true
	} else {
		document.items = append(document.items, &patchItem{node: &yaml.Node{
			Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "id"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: id},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "config"},
				node,
			},
		}, dirty: true})
	}
	return atomicwrite.WriteFileAtomic(filename, []byte(document.String()), atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
}

// yamlNodeOf converts a plain Go/JSON value into a YAML node tree.
func yamlNodeOf(value any) (*yaml.Node, error) {
	data, err := yaml.Marshal(value)
	if err != nil {
		return nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, err
	}
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		return node.Content[0], nil
	}
	return &node, nil
}

// mappingOf returns the node's mapping, if it is one.
func mappingOf(node *yaml.Node) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	return node
}

func mappingHasKey(mapping *yaml.Node, key string) bool { return mappingGet(mapping, key) != nil }

// mappingGet returns the value of key in a mapping node.
func mappingGet(mapping *yaml.Node, key string) *yaml.Node {
	for pair := 0; pair+1 < len(mapping.Content); pair += 2 {
		if mapping.Content[pair].Value == key {
			return mapping.Content[pair+1]
		}
	}
	return nil
}

// stringOf is a scalar node's string value.
func stringOf(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	return node.Value
}

// replaceValue rewrites one scalar's text inside a block item, keeping the
// rest of the line (and any trailing comment) byte for byte.
func replaceValue(body *string, dashLine int, node *yaml.Node, wanted string) error {
	lines := splitLines(*body)
	relative := node.Line - 1 - dashLine
	if relative < 0 || relative >= len(lines) {
		return fmt.Errorf("Profile patch item %q is not on one line", node.Value)
	}
	line := lines[relative]
	newline := ""
	if strings.HasSuffix(line, "\n") {
		line, newline = strings.TrimSuffix(line, "\n"), "\n"
	}
	line = strings.TrimSuffix(line, "\r")
	start := node.Column - 1
	if start < 0 || start > len(line) {
		return fmt.Errorf("Profile patch item %q starts outside its line", node.Value)
	}
	end := valueEnd(line, start)
	lines[relative] = line[:start] + wanted + line[end:] + newline
	*body = strings.Join(lines, "")
	return nil
}

// valueEnd finds the end of the scalar, alias, or flow collection that starts
// at start on line, leaving a trailing comment or a flow separator intact.
func valueEnd(line string, start int) int {
	if start >= len(line) {
		return start
	}
	switch line[start] {
	case '{', '[':
		depth := 0
		for index := start; index < len(line); index++ {
			switch line[index] {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return index + 1
				}
			}
		}
		return len(line)
	case '\'', '"':
		quote := line[start]
		for index := start + 1; index < len(line); index++ {
			if line[index] == quote {
				return index + 1
			}
		}
		return len(line)
	}
	end := len(line)
	for index := start; index < len(line); index++ {
		if line[index] == ',' || line[index] == '}' || line[index] == ']' {
			end = index
			break
		}
		if line[index] == '#' && index > start && (line[index-1] == ' ' || line[index-1] == '\t') {
			end = index
			break
		}
	}
	for end > start && (line[end-1] == ' ' || line[end-1] == '\t') {
		end--
	}
	return end
}

// renderBlockItem renders one item as a block sequence entry, the way eemeli
// renders a mapping added to a block sequence.
func renderBlockItem(node *yaml.Node) string {
	mapping := mappingOf(node)
	if mapping == nil {
		return "- " + renderFlow(node) + "\n"
	}
	var out strings.Builder
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		prefix := "  "
		if index == 0 {
			prefix = "- "
		}
		out.WriteString(prefix + renderFlow(mapping.Content[index]) + ": " + renderFlow(mapping.Content[index+1]) + "\n")
	}
	return out.String()
}

// renderFlow renders one item as eemeli renders flow collections.
func renderFlow(node *yaml.Node) string {
	switch node.Kind {
	case yaml.MappingNode:
		pairs := make([]string, 0, len(node.Content)/2)
		for index := 0; index+1 < len(node.Content); index += 2 {
			pairs = append(pairs, renderFlow(node.Content[index])+": "+renderFlow(node.Content[index+1]))
		}
		return "{ " + strings.Join(pairs, ", ") + " }"
	case yaml.SequenceNode:
		items := make([]string, 0, len(node.Content))
		for _, child := range node.Content {
			items = append(items, renderFlow(child))
		}
		return "[ " + strings.Join(items, ", ") + " ]"
	case yaml.AliasNode:
		return "*" + node.Value
	case yaml.ScalarNode:
		if node.Tag == "!!js" {
			return "!!js " + node.Value
		}
		if node.Tag == "!!bool" || node.Tag == "!!int" || node.Tag == "!!float" || node.Tag == "!!null" {
			return node.Value
		}
		return renderPlain(node.Value)
	}
	return node.Value
}

// renderPlain writes a string scalar, quoting it when the plain form would
// read as something else.
func renderPlain(value string) string {
	if value == "" || strings.ContainsAny(value, ":,{}[]#&*!|>'\"%@`\n\t") || strings.HasPrefix(value, " ") || strings.HasSuffix(value, " ") {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	switch value {
	case "true", "false", "null", "~", "yes", "no", "on", "off":
		return "'" + value + "'"
	}
	if _, err := fmt.Sscan(value, new(float64)); err == nil {
		return "'" + value + "'"
	}
	return value
}

// WritePluginInsert appends one `insert: [{ id, name }]` patch that adds a row
// to a profile's own layer. This is this build's narrowed `plugin add`
// (apps/cli/PARITY.md deviation 9): DSH installs a package with pnpm and the
// row arrives with it, while ZeoKeel's rows are compiled in, so "add" can only
// mean "declare this compiled row in the profile". The writer is the same
// comment-preserving patch editor every other profile edit uses.
func WritePluginInsert(profile *appboot.ProfileContext, id, name string) error {
	filename := profile.PatchPath
	text, err := os.ReadFile(filename)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		text = []byte("[]\n")
	}
	document, err := parsePatchDocument(string(text))
	if err != nil {
		return err
	}
	row := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "id"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: id},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: name},
	}}
	document.items = append(document.items, &patchItem{node: &yaml.Node{
		Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "insert"},
			{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{row}},
		},
	}, dirty: true})
	return atomicwrite.WriteFileAtomic(filename, []byte(document.String()), atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
}
