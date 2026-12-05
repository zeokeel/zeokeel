// Go-only serialization for Include's write-back: the YAML emitter reuses the
// eemeli stringifier port (internal/eemeliyaml) with Include's dialect options
// (`singleQuote: true`, `!!js` scalars, no anchors), and JSON matches
// `JSON.stringify(data, null, 2)`.
package include

import (
	"math"
	"sort"
	"strconv"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// StringifyEntryYAML serializes a value in Include's YAML dialect: YAML 1.2
// core schema with `!!js` scalars, single-quoted strings and two-space
// indentation. The output ends with a newline and never contains anchors or
// aliases.
//
// Entry option keys are written as the Loader keeps them (`id`, `name`, the
// remaining keys sorted, `config` last), which is the order DSH's `sortKeys`
// gives an updated entry; DSH's writer otherwise keeps the file's own key
// order, which a Go map cannot carry (PARITY.md).
func StringifyEntryYAML(value any) string {
	ctx := &eemeliyaml.Ctx{Indent: "", SingleQuote: true}
	return eemeliyaml.StringifyNode(dumpNode(value), ctx, nil, nil) + "\n"
}

// sortedOptionKeys is `sortKeys`' order for the keys of a value: id, name, the
// rest sorted, config last.
func sortedOptionKeys(value map[string]any) []string {
	var keys []string
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range []string{"id", "name"} {
		if _, ok := value[key]; ok {
			out = append(out, key)
		}
	}
	for _, key := range keys {
		if key == "id" || key == "name" || key == "config" {
			continue
		}
		out = append(out, key)
	}
	if _, ok := value["config"]; ok {
		out = append(out, "config")
	}
	return out
}

// dumpNode builds the stringify model of a plain value.
func dumpNode(value any) eemeliyaml.Node {
	if expr, ok := jsExprOf(value); ok {
		return &eemeliyaml.Scalar{Value: expr, Tag: "!!js"}
	}
	switch typed := value.(type) {
	case nil:
		return &eemeliyaml.Scalar{Value: nil}
	case string:
		return &eemeliyaml.Scalar{Value: typed}
	case bool:
		return &eemeliyaml.Scalar{Value: typed}
	case float64:
		return &eemeliyaml.Scalar{Value: typed}
	case float32:
		return &eemeliyaml.Scalar{Value: float64(typed)}
	case int:
		return &eemeliyaml.Scalar{Value: float64(typed)}
	case int64:
		return &eemeliyaml.Scalar{Value: float64(typed)}
	}
	if ordered, ok := value.(*sf.Object); ok {
		// A config object keeps the member order the file wrote (D12); DSH's
		// stringify writes a JS object in own-key order.
		node := &eemeliyaml.Map{}
		ordered.Range(func(key string, item sf.Value) bool {
			node.Items = append(node.Items, &eemeliyaml.Pair{
				Key:   &eemeliyaml.Scalar{Value: key},
				Value: dumpNode(item),
			})
			return true
		})
		return node
	}
	if object, ok := loader.AsMap(value); ok {
		node := &eemeliyaml.Map{}
		for _, key := range sortedOptionKeys(object) {
			node.Items = append(node.Items, &eemeliyaml.Pair{
				Key:   &eemeliyaml.Scalar{Value: key},
				Value: dumpNode(object[key]),
			})
		}
		return node
	}
	if list, ok := loader.AsSlice(value); ok {
		node := &eemeliyaml.Seq{}
		for _, item := range list {
			node.Items = append(node.Items, dumpNode(item))
		}
		return node
	}
	return &eemeliyaml.Scalar{Value: value}
}

// jsExprOf reads a serialized expression node.
func jsExprOf(value any) (string, bool) {
	switch typed := value.(type) {
	case loader.JsExpr:
		return typed.Expr, true
	case *loader.JsExpr:
		if typed != nil {
			return typed.Expr, true
		}
	}
	return "", false
}

// stringifyJSON is `JSON.stringify(value, null, 2)`: two-space indentation, no
// trailing newline and no HTML escaping.
func stringifyJSON(value any) string {
	var out []byte
	out = appendJSON(out, value, 0)
	return string(out)
}

func appendJSON(out []byte, value any, depth int) []byte {
	indent := func(level int) {
		for range level {
			out = append(out, ' ', ' ')
		}
	}
	if expr, ok := jsExprOf(value); ok {
		// a serialized expression has no JSON form; write the marker object
		return appendJSON(out, map[string]any{"__jsExpr": expr}, depth)
	}
	if ordered, ok := value.(*sf.Object); ok {
		if ordered.Len() == 0 {
			return append(out, '{', '}')
		}
		out = append(out, '{', '\n')
		index := 0
		last := ordered.Len() - 1
		ordered.Range(func(key string, item sf.Value) bool {
			indent(depth + 1)
			out = appendJSONString(out, key)
			out = append(out, ':', ' ')
			out = appendJSON(out, item, depth+1)
			if index < last {
				out = append(out, ',')
			}
			out = append(out, '\n')
			index++
			return true
		})
		indent(depth)
		return append(out, '}')
	}
	if object, ok := loader.AsMap(value); ok {
		if len(object) == 0 {
			return append(out, '{', '}')
		}
		out = append(out, '{', '\n')
		keys := sortedOptionKeys(object)
		for index, key := range keys {
			indent(depth + 1)
			out = appendJSONString(out, key)
			out = append(out, ':', ' ')
			out = appendJSON(out, object[key], depth+1)
			if index < len(keys)-1 {
				out = append(out, ',')
			}
			out = append(out, '\n')
		}
		indent(depth)
		return append(out, '}')
	}
	if list, ok := loader.AsSlice(value); ok {
		if len(list) == 0 {
			return append(out, '[', ']')
		}
		out = append(out, '[', '\n')
		for index, item := range list {
			indent(depth + 1)
			out = appendJSON(out, item, depth+1)
			if index < len(list)-1 {
				out = append(out, ',')
			}
			out = append(out, '\n')
		}
		indent(depth)
		return append(out, ']')
	}
	switch typed := value.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		if typed {
			return append(out, "true"...)
		}
		return append(out, "false"...)
	case string:
		return appendJSONString(out, typed)
	case float64:
		return append(out, jsonNumber(typed)...)
	case float32:
		return append(out, jsonNumber(float64(typed))...)
	case int:
		return append(out, strconv.FormatInt(int64(typed), 10)...)
	case int64:
		return append(out, strconv.FormatInt(typed, 10)...)
	}
	return appendJSONString(out, "null")
}

// jsonNumber is JavaScript's number to string conversion for JSON.
func jsonNumber(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return "null"
	}
	if value == math.Trunc(value) && math.Abs(value) < 1e21 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func appendJSONString(out []byte, value string) []byte {
	out = append(out, '"')
	for _, char := range value {
		switch char {
		case '"':
			out = append(out, '\\', '"')
		case '\\':
			out = append(out, '\\', '\\')
		case '\n':
			out = append(out, '\\', 'n')
		case '\r':
			out = append(out, '\\', 'r')
		case '\t':
			out = append(out, '\\', 't')
		default:
			if char < 0x20 {
				out = append(out, '\\', 'u', '0', '0', hexDigit(byte(char)>>4), hexDigit(byte(char)))
				continue
			}
			out = append(out, string(char)...)
		}
	}
	return append(out, '"')
}

func hexDigit(value byte) byte {
	if value < 10 {
		return '0' + value
	}
	return 'a' + value - 10
}
