// Go-only support for DSH packages/boot/config-editor/src/index.ts: the
// comment-keeping profile patch edit DSH performs with eemeli `yaml`
// (`parseDocument` → Document/YAMLSeq/YAMLMap edits → `String(document)`).
//
// yaml.v3 parses the patch and locates its top-level items. The text of every
// item, the leading comment run above it, the file header and the trailing
// comment stay byte for byte unless an edit touches them; an edited or new
// item is rendered with the eemeli stringifier port (internal/eemeliyaml), and
// a moved comment is rendered as eemeli renders `commentBefore` /
// `Document.comment` (see PARITY.md for what this does not reproduce).

package configeditor

import (
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	"github.com/zeokeel/zeokeel/third_party/loader"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// errNotSequence is DSH's refusal of a patch whose contents is not a sequence.
var errNotSequence = errors.New("Profile patch must be a YAML sequence")

// patchItem is one top-level item of the patch sequence.
type patchItem struct {
	// leading is the verbatim run of blank and column-0 comment lines above
	// the item; comments are its comment lines (eemeli `commentBefore`), and
	// blank records a blank line in the run (eemeli `spaceBefore`).
	leading  string
	comments []string
	blank    bool
	// leadingDirty re-renders the run from blank and comments.
	leadingDirty bool
	// body is the verbatim item text (from its `-` line, newline-terminated).
	body  string
	model eemeliyaml.Node
	// dirty re-renders the item from model.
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

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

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

// parsePatchDocument is eemeli `parseDocument(text, { customTags: [js] })`
// plus the sequence check DSH applies to it.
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
		doc.prelude = strings.Join(lines[:min(start, len(lines))], "")
		for _, node := range root.Content {
			doc.items = append(doc.items, &patchItem{model: eemeliyaml.ToModel(node), dirty: true})
		}
		// Text after the flow sequence: only comment lines are kept.
		end := start + 1
		for end < len(lines) && strings.Count(strings.Join(lines[start:end], ""), "[") > strings.Count(strings.Join(lines[start:end], ""), "]") {
			end++
		}
		doc.trailer = strings.Join(lines[min(end, len(lines)):], "")
		doc.trailerComments = commentLines(lines[min(end, len(lines)):])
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
	// The trailer starts at the first blank or comment line of the final run.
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
			model:    eemeliyaml.ToModel(node),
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
	doc.trailer = strings.Join(lines[end:], "")
	doc.trailerComments = commentLines(lines[end:])
	return doc, nil
}

func isDashLine(line string, indent int) bool {
	if len(line) <= indent || strings.TrimSpace(line[:indent]) != "" {
		return false
	}
	rest := line[indent:]
	return rest == "-\n" || rest == "-" || strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "-\t") || strings.HasPrefix(rest, "-\r")
}

// String is eemeli `String(document)` with the root sequence in block style
// (DSH sets `document.contents.flow = false`).
func (d *patchDocument) String() string {
	var out strings.Builder
	out.WriteString(d.prelude)
	if len(d.items) == 0 {
		out.WriteString("[]\n")
	}
	for _, item := range d.items {
		switch {
		case item.leadingDirty:
			if item.blank {
				out.WriteString("\n")
			}
			for _, comment := range item.comments {
				out.WriteString(comment + "\n")
			}
		default:
			out.WriteString(item.leading)
		}
		if item.dirty || d.flow {
			out.WriteString(eemeliyaml.StringifyNode(&eemeliyaml.Seq{Items: []eemeliyaml.Node{item.model}}, rootCtx(), nil, nil) + "\n")
		} else {
			out.WriteString(item.body)
		}
	}
	if d.trailerDirty {
		if len(d.trailerComments) > 0 {
			out.WriteString("\n" + strings.Join(d.trailerComments, "\n") + "\n")
		}
	} else {
		out.WriteString(d.trailer)
	}
	return out.String()
}

// rootCtx is the document-level stringify context.
func rootCtx() *eemeliyaml.Ctx { return &eemeliyaml.Ctx{Indent: ""} }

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
		// eemeli replaces the sequence's commentBefore: the header is the
		// deleted comment.
		d.prelude = strings.Join(item.comments, "\n") + "\n"
		return
	}
	d.trailerComments = append(append([]string(nil), item.comments...), d.trailerComments...)
	d.trailerDirty = true
}

// add appends an item (eemeli `document.add(node)`).
func (d *patchDocument) add(node eemeliyaml.Node) {
	d.items = append(d.items, &patchItem{model: node, dirty: true})
}

// mapOf is `isMap(node)`.
func mapOf(node eemeliyaml.Node) (*eemeliyaml.Map, bool) {
	m, ok := node.(*eemeliyaml.Map)
	return m, ok
}

// stringValue is `document.getIn([index, key])` compared with a string.
func stringValue(node eemeliyaml.Node) (string, bool) {
	scalar, ok := node.(*eemeliyaml.Scalar)
	if !ok {
		return "", false
	}
	s, ok := scalar.Value.(string)
	return s, ok
}

// createNode is eemeli `document.createNode(value)` for a plain value,
// followed by DSH's visit that turns a lone `{ __jsExpr }` map into a `!!js`
// scalar. Go maps have no key order: keys are written sorted (PARITY.md).
func createNode(value any) eemeliyaml.Node {
	if expr, ok := jsExpr(value); ok {
		return &eemeliyaml.Scalar{Value: expr, Tag: "!!js"}
	}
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
	case int:
		return &eemeliyaml.Scalar{Value: float64(v)}
	case int64:
		return &eemeliyaml.Scalar{Value: float64(v)}
	case orderedMap:
		out := &eemeliyaml.Map{}
		for _, field := range v {
			out.Items = append(out.Items, &eemeliyaml.Pair{Key: &eemeliyaml.Scalar{Value: field.key}, Value: createNode(field.value)})
		}
		return out
	case *sf.Object:
		// An ordered config object keeps its member order in the document, as
		// DSH's writer keeps the order of the object it was handed (D12).
		if v == nil {
			return &eemeliyaml.Scalar{Value: nil}
		}
		out := &eemeliyaml.Map{}
		v.Range(func(key string, item sf.Value) bool {
			out.Items = append(out.Items, &eemeliyaml.Pair{Key: &eemeliyaml.Scalar{Value: key}, Value: createNode(item)})
			return true
		})
		return out
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map:
		keys := make([]string, 0, rv.Len())
		for _, k := range rv.MapKeys() {
			keys = append(keys, fmt.Sprint(k.Interface()))
		}
		sort.Strings(keys)
		out := &eemeliyaml.Map{}
		for _, key := range keys {
			out.Items = append(out.Items, &eemeliyaml.Pair{Key: &eemeliyaml.Scalar{Value: key}, Value: createNode(rv.MapIndex(reflect.ValueOf(key).Convert(rv.Type().Key())).Interface())})
		}
		return out
	case reflect.Slice, reflect.Array:
		out := &eemeliyaml.Seq{}
		for i := range rv.Len() {
			out.Items = append(out.Items, createNode(rv.Index(i).Interface()))
		}
		return out
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return &eemeliyaml.Scalar{Value: float64(rv.Convert(reflect.TypeFor[float64]()).Float())}
	}
	return &eemeliyaml.Scalar{Value: fmt.Sprint(value)}
}

// orderedMap is a key-ordered map node built by this package (rows keep
// DSH's `{ id, name, config }` order).
type orderedMap []orderedField

type orderedField struct {
	key   string
	value any
}

// jsExpr recognizes a serialized `!!js` expression: the Loader's JsExpr or
// DSH's `{ __jsExpr: string }` object.
func jsExpr(value any) (string, bool) {
	switch v := value.(type) {
	case loader.JsExpr:
		return v.Expr, true
	case *loader.JsExpr:
		if v != nil {
			return v.Expr, true
		}
	case map[string]any:
		if expr, ok := v["__jsExpr"].(string); ok && len(v) == 1 {
			return expr, true
		}
	}
	return "", false
}

// plainJS converts loaded patch values to the shape DSH reads from
// parseEntryYaml: a `!!js` scalar is `{ __jsExpr }`, numbers are float64.
func plainJS(value any) any {
	if expr, ok := jsExpr(value); ok {
		return map[string]any{"__jsExpr": expr}
	}
	switch v := value.(type) {
	case *sf.Object:
		// An ordered config object becomes the plain object with the same
		// members (the patch document carries no order); `!!js` members keep
		// their marker.
		if v == nil {
			return nil
		}
		out := make(map[string]any, v.Len())
		v.Range(func(key string, item sf.Value) bool {
			out[key] = plainJS(item)
			return true
		})
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = plainJS(item)
		}
		return out
	case loader.EntryOptions:
		return plainJS(map[string]any(v))
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = plainJS(item)
		}
		return out
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case float64:
		if math.IsNaN(v) {
			return v
		}
	}
	return value
}
