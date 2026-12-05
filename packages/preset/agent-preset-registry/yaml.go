// Go-only stand-in for `stringifyEntryYaml` (@deepseek-ai/cordis-plugin-include)
// as `AgentPresetRegistry.readDocument` calls it: the entry list rendered in
// the Loader's own YAML dialect (`!!js` expressions as tagged scalars) with
// `{ lineWidth: -1 }`, through the eemeli `yaml` stringifier port.

package agentpresetregistry

import (
	"fmt"
	"reflect"
	"sort"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// entryKeyOrder is the order entry options are written in. Parsed rows are Go
// maps, which keep no key order; DSH writes the declared order, which the
// shipped and editor-written entries always follow.
var entryKeyOrder = []string{"id", "name", "group", "disabled", "isolate", "intercept", "inject", "config"}

func stringifyEntryYAML(rows any) string {
	ctx := &eemeliyaml.Ctx{Indent: "", LineWidth: -1, SingleQuote: true}
	return eemeliyaml.StringifyNode(entryListNode(rows), ctx, nil, nil) + "\n"
}

func entryListNode(rows any) eemeliyaml.Node {
	list, ok := asList(rows)
	if !ok {
		return valueNode(rows)
	}
	seq := &eemeliyaml.Seq{}
	for _, item := range list {
		row, ok := asRow(item)
		if !ok {
			seq.Items = append(seq.Items, valueNode(item))
			continue
		}
		seq.Items = append(seq.Items, entryNode(row))
	}
	if len(seq.Items) == 0 {
		seq.Flow = true
	}
	return seq
}

func entryNode(row map[string]any) eemeliyaml.Node {
	out := &eemeliyaml.Map{}
	seen := map[string]bool{}
	add := func(key string) {
		seen[key] = true
		value := row[key]
		var node eemeliyaml.Node
		if key == "config" && row["group"] == true {
			node = entryListNode(value)
		} else {
			node = valueNode(value)
		}
		out.Items = append(out.Items, &eemeliyaml.Pair{Key: &eemeliyaml.Scalar{Value: key}, Value: node})
	}
	for _, key := range entryKeyOrder {
		if _, ok := row[key]; ok {
			add(key)
		}
	}
	rest := make([]string, 0, len(row))
	for key := range row {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		add(key)
	}
	return out
}

func valueNode(value any) eemeliyaml.Node {
	if expr, ok := jsExprText(value); ok {
		return &eemeliyaml.Scalar{Value: expr, Tag: "!!js"}
	}
	switch v := value.(type) {
	case nil:
		return &eemeliyaml.Scalar{Value: nil}
	case string, bool, float64:
		return &eemeliyaml.Scalar{Value: v}
	case int:
		return &eemeliyaml.Scalar{Value: float64(v)}
	case int64:
		return &eemeliyaml.Scalar{Value: float64(v)}
	case loader.EntryOptions:
		return valueNode(map[string]any(v))
	case map[string]any:
		out := &eemeliyaml.Map{}
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			out.Items = append(out.Items, &eemeliyaml.Pair{Key: &eemeliyaml.Scalar{Value: key}, Value: valueNode(v[key])})
		}
		if len(out.Items) == 0 {
			out.Flow = true
		}
		return out
	case []any:
		out := &eemeliyaml.Seq{}
		for _, item := range v {
			out.Items = append(out.Items, valueNode(item))
		}
		if len(out.Items) == 0 {
			out.Flow = true
		}
		return out
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		items := make([]any, rv.Len())
		for i := range items {
			items[i] = rv.Index(i).Interface()
		}
		return valueNode(items)
	case reflect.Map:
		m := map[string]any{}
		for _, key := range rv.MapKeys() {
			m[fmt.Sprint(key.Interface())] = rv.MapIndex(key).Interface()
		}
		return valueNode(m)
	}
	return &eemeliyaml.Scalar{Value: fmt.Sprint(value)}
}
