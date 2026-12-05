// Package eemeliyaml is Go-only (CONVENTIONS.md §1 internal/): the shared port
// of the eemeli `yaml` v2.9.1 behaviour DSH relies on, used by
// packages/credentials/credentials-local and packages/boot/config-editor.
//
// This file: eemeli `yaml` v2.9.1 `parseDocument(text, { prettyErrors: true, uniqueKeys:
// true })` + `toJS()` semantics on top of gopkg.in/yaml.v3's node parser.
//
// yaml.v3 parses the text; this file re-resolves every plain scalar with the
// YAML 1.2 core schema eemeli uses (yaml.v3 resolves some 1.1 forms such as
// `017` or `1_000` as numbers), rejects duplicate keys as eemeli's
// `uniqueKeys` does (DUPLICATE_KEY at the second key), and builds JavaScript
// values: mappings become ordered objects with JavaScript's own-key order.

package eemeliyaml

import (
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// yamlError is one parse error: an eemeli error code and its 1-based
// position (line 0 = unknown).
type Error struct {
	Code      string
	Line, Col int
}

// describe is DSH describeYamlError: the code with its line and column, never
// the parser's message (which quotes the offending line, a secret here).
func (e Error) Describe() string {
	if e.Line <= 0 {
		return e.Code
	}
	return fmt.Sprintf("%s at line %d, column %d", e.Code, e.Line, e.Col)
}

// parsedYAML is one parsed document: its root content node (nil for an empty
// or comment-only document) and its errors.
type Parsed struct {
	Root   *yaml.Node
	Errors []Error
}

// yaml12Directive is rewritten to the 1.1 directive yaml.v3 accepts (same
// length, so positions are unchanged); eemeli reads both.
var yaml12Directive = regexp.MustCompile(`(?m)^%YAML 1\.2`)

func Parse(text string) Parsed {
	source := yaml12Directive.ReplaceAllString(text, "%YAML 1.1")
	decoder := yaml.NewDecoder(strings.NewReader(source))
	var document yaml.Node
	err := decoder.Decode(&document)
	if errors.Is(err, io.EOF) {
		return Parsed{}
	}
	if err != nil {
		return Parsed{Errors: []Error{mapYAMLv3Error(err)}}
	}
	var result Parsed
	if len(document.Content) > 0 {
		result.Root = document.Content[0]
	}
	var second yaml.Node
	if err := decoder.Decode(&second); !errors.Is(err, io.EOF) {
		line := second.Line
		if err != nil || line <= 0 {
			line = 0
		}
		result.Errors = append(result.Errors, Error{Code: "MULTIPLE_DOCS", Line: line, Col: 1})
	}
	if result.Root != nil {
		checkUniqueKeys(result.Root, map[*yaml.Node]bool{}, &result.Errors)
	}
	return result
}

var yamlV3ErrorLine = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)

// mapYAMLv3Error maps a yaml.v3 parser error to the closest eemeli error
// code and the line yaml.v3 reports (column 1; yaml.v3 reports no column).
func mapYAMLv3Error(err error) Error {
	message := err.Error()
	line := 0
	if match := yamlV3ErrorLine.FindStringSubmatch(message); match != nil {
		line, _ = strconv.Atoi(match[1])
		message = match[2]
	} else {
		message = strings.TrimPrefix(message, "yaml: ")
	}
	code := "UNEXPECTED_TOKEN"
	switch {
	case strings.Contains(message, "unexpected end of stream"),
		strings.Contains(message, "did not find expected ',' or"),
		strings.Contains(message, "did not find expected ':'"):
		code = "MISSING_CHAR"
	case strings.Contains(message, "did not find expected key"),
		strings.Contains(message, "did not find expected <document start>"),
		strings.Contains(message, "did not find expected '-' indicator"):
		code = "BAD_INDENT"
	case strings.Contains(message, "mapping values are not allowed"):
		code = "BLOCK_AS_IMPLICIT_KEY"
	case strings.Contains(message, "incompatible YAML document"),
		strings.Contains(message, "directive"):
		code = "BAD_DIRECTIVE"
	case strings.Contains(message, "unknown anchor"):
		code = "BAD_ALIAS"
	case strings.Contains(message, "cannot start any token"):
		code = "TAB_AS_INDENT"
	}
	col := 0
	if line > 0 {
		col = 1
	}
	return Error{Code: code, Line: line, Col: col}
}

// checkUniqueKeys reports DUPLICATE_KEY for a mapping key equal to an earlier
// one (eemeli: `a === b || (isScalar(a) && isScalar(b) && a.value === b.value)`).
func checkUniqueKeys(node *yaml.Node, seen map[*yaml.Node]bool, out *[]Error) {
	if node == nil || seen[node] {
		return
	}
	seen[node] = true
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			for j := 0; j < i; j += 2 {
				if sameKey(node.Content[j], key) {
					*out = append(*out, Error{Code: "DUPLICATE_KEY", Line: key.Line, Col: key.Column})
					break
				}
			}
		}
		for _, child := range node.Content {
			checkUniqueKeys(child, seen, out)
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			checkUniqueKeys(child, seen, out)
		}
	}
}

func sameKey(a, b *yaml.Node) bool {
	if a == b {
		return true
	}
	if a.Kind != yaml.ScalarNode || b.Kind != yaml.ScalarNode {
		return false
	}
	return jsStrictEqual(ResolveScalar(a), ResolveScalar(b))
}

// jsStrictEqual is `===` over resolved scalar values.
func jsStrictEqual(a, b any) bool {
	an, aNum := JSNumber(a)
	bn, bNum := JSNumber(b)
	if aNum || bNum {
		return aNum && bNum && an == bn
	}
	return a == b
}

// jsNumber reports a JavaScript number value.
func JSNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

const MaxSafeInteger = 1<<53 - 1

// numberFromInt is a parsed integer as JavaScript holds it: an exact int64
// while it is a safe integer, otherwise the nearest float64.
func numberFromInt(text string, base int) any {
	value, ok := new(big.Int).SetString(text, base)
	if !ok {
		return text
	}
	if value.IsInt64() && math.Abs(float64(value.Int64())) <= MaxSafeInteger {
		return value.Int64()
	}
	f, _ := new(big.Float).SetInt(value).Float64()
	return f
}

// resolveScalar resolves one scalar node with the YAML 1.2 core schema:
// nil, bool, int64, float64, or string.
func ResolveScalar(node *yaml.Node) any {
	if node.Style&yaml.TaggedStyle != 0 {
		switch node.Tag {
		case "!!str", "tag:yaml.org,2002:str":
			return node.Value
		case "!!null", "tag:yaml.org,2002:null":
			return nil
		case "!!bool", "!!int", "!!float", "tag:yaml.org,2002:bool", "tag:yaml.org,2002:int", "tag:yaml.org,2002:float":
			return resolvePlain(node.Value)
		}
		// eemeli warns (TAG_RESOLVE_FAILED) and keeps the string.
		return node.Value
	}
	if node.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return node.Value
	}
	return resolvePlain(node.Value)
}

// resolvePlain is eemeli's findScalarTagByTest over the core schema tags in
// schema order.
func resolvePlain(value string) any {
	switch {
	case nullTest.MatchString(value):
		return nil
	case boolTest.MatchString(value):
		return value[0] == 't' || value[0] == 'T'
	case intOctTest.MatchString(value):
		return numberFromInt(value[2:], 8)
	case intTest.MatchString(value):
		return numberFromInt(strings.TrimPrefix(value, "+"), 10)
	case intHexTest.MatchString(value):
		return numberFromInt(value[2:], 16)
	case floatNaNTest.MatchString(value):
		if strings.EqualFold(value[len(value)-3:], "nan") {
			return math.NaN()
		}
		if value[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	case floatExpTest.MatchString(value), floatTest.MatchString(value):
		f, _ := strconv.ParseFloat(value, 64)
		return f
	}
	return value
}

// jsObject is a JavaScript plain object: own keys in JavaScript order
// (array-index keys ascending, then insertion order).
type JSObject struct {
	Keys   []string
	Values map[string]any
}

func NewJSObject() *JSObject { return &JSObject{Values: map[string]any{}} }

func (o *JSObject) Set(key string, value any) {
	if _, ok := o.Values[key]; !ok {
		o.Keys = append(o.Keys, key)
	}
	o.Values[key] = value
}

func (o *JSObject) Has(key string) bool {
	_, ok := o.Values[key]
	return ok
}

// ownKeys returns the keys in JavaScript's OrdinaryOwnPropertyKeys order.
func (o *JSObject) OwnKeys() []string {
	var indices []string
	var named []string
	for _, key := range o.Keys {
		if isArrayIndex(key) {
			indices = append(indices, key)
		} else {
			named = append(named, key)
		}
	}
	sortArrayIndices(indices)
	return append(indices, named...)
}

func isArrayIndex(key string) bool {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return false
	}
	n, err := strconv.ParseUint(key, 10, 64)
	return err == nil && n < 1<<32-1
}

func sortArrayIndices(keys []string) {
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0; j-- {
			a, _ := strconv.ParseUint(keys[j-1], 10, 64)
			b, _ := strconv.ParseUint(keys[j], 10, 64)
			if a <= b {
				break
			}
			keys[j-1], keys[j] = keys[j], keys[j-1]
		}
	}
}

// cyclicValue marks an alias that refers to one of its own ancestors: the
// JavaScript value would be a cyclic structure.
type CyclicValue struct{}

// toJS is eemeli Document.toJS for one node.
func ToJS(node *yaml.Node, path map[*yaml.Node]bool) any {
	switch node.Kind {
	case yaml.AliasNode:
		if node.Alias == nil {
			return nil
		}
		if path[node.Alias] {
			return CyclicValue{}
		}
		return ToJS(node.Alias, path)
	case yaml.ScalarNode:
		return ResolveScalar(node)
	case yaml.SequenceNode:
		path[node] = true
		defer delete(path, node)
		out := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			out = append(out, ToJS(child, path))
		}
		return out
	case yaml.MappingNode:
		path[node] = true
		defer delete(path, node)
		out := NewJSObject()
		for i := 0; i+1 < len(node.Content); i += 2 {
			out.Set(jsKey(ToJS(node.Content[i], path)), ToJS(node.Content[i+1], path))
		}
		return out
	}
	return nil
}

// jsKey is eemeli stringifyKey for a JavaScript object key.
func jsKey(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return jsNumberToString(v)
	}
	return JSONValue(value)
}

// jsNumberToString is String(n) including the non-finite values.
func jsNumberToString(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "Infinity"
	case math.IsInf(v, -1):
		return "-Infinity"
	}
	return jsNumberString(v)
}

// jsonValue is JSON.stringify for a toJS value (used in diagnostics only for
// non-secret values such as the version).
func JSONValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return JSONStringify(v)
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "null"
		}
		return jsNumberString(v)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = JSONValue(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case *JSObject:
		keys := v.OwnKeys()
		parts := make([]string, len(keys))
		for i, key := range keys {
			parts[i] = JSONStringify(key) + ":" + JSONValue(v.Values[key])
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	return "null"
}

// plainValue converts a toJS value to the Go shape records carry: maps become
// map[string]any.
func PlainValue(value any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = PlainValue(item)
		}
		return out
	case *JSObject:
		out := make(map[string]any, len(v.Keys))
		for _, key := range v.Keys {
			out[key] = PlainValue(v.Values[key])
		}
		return out
	}
	return value
}

// toModel converts a parsed node to the stringify model, keeping each
// scalar's style, source spelling, number format, anchor, and explicit tag
// as eemeli's parsed nodes do (parsed with intAsBigInt, as DSH's mutable
// document is).
func ToModel(node *yaml.Node) Node {
	tag := ""
	if node.Style&yaml.TaggedStyle != 0 {
		tag = node.Tag
	}
	switch node.Kind {
	case yaml.AliasNode:
		return &Alias{Source: node.Value}
	case yaml.MappingNode:
		out := &Map{Flow: node.Style&yaml.FlowStyle != 0, Anchor: node.Anchor, Tag: tag}
		for i := 0; i+1 < len(node.Content); i += 2 {
			out.Items = append(out.Items, &Pair{Key: ToModel(node.Content[i]), Value: ToModel(node.Content[i+1])})
		}
		return out
	case yaml.SequenceNode:
		out := &Seq{Flow: node.Style&yaml.FlowStyle != 0, Anchor: node.Anchor, Tag: tag}
		for _, child := range node.Content {
			out.Items = append(out.Items, ToModel(child))
		}
		return out
	}
	scalar := &Scalar{Anchor: node.Anchor, Tag: tag, Type: scalarType(node)}
	value := ResolveScalar(node)
	switch v := value.(type) {
	case nil, bool:
		scalar.Value = v
		scalar.Source, scalar.HasSource = node.Value, true
	case int64, float64:
		scalar.Value = modelNumber(node.Value, v)
		switch {
		case intOctTest.MatchString(node.Value):
			scalar.Format = "OCT"
		case intHexTest.MatchString(node.Value):
			scalar.Format = "HEX"
		case floatExpTest.MatchString(node.Value):
			scalar.Format = "EXP"
		case floatTest.MatchString(node.Value):
			if dot := strings.IndexByte(node.Value, '.'); dot != -1 && strings.HasSuffix(node.Value, "0") {
				scalar.MinFractionDigits = len(node.Value) - dot - 1
			}
		}
	default:
		scalar.Value = value
	}
	return scalar
}

// modelNumber keeps an integer exact (eemeli intAsBigInt) and a float as a
// JS number.
func modelNumber(source string, value any) any {
	text := strings.TrimPrefix(source, "+")
	switch {
	case intOctTest.MatchString(source):
		n, _ := new(big.Int).SetString(source[2:], 8)
		return n
	case intHexTest.MatchString(source):
		n, _ := new(big.Int).SetString(source[2:], 16)
		return n
	case intTest.MatchString(source):
		n, _ := new(big.Int).SetString(text, 10)
		return n
	}
	if f, ok := value.(float64); ok {
		return f
	}
	return float64(value.(int64))
}

func scalarType(node *yaml.Node) string {
	switch {
	case node.Style&yaml.DoubleQuotedStyle != 0:
		return typeQuoteDouble
	case node.Style&yaml.SingleQuotedStyle != 0:
		return typeQuoteSingle
	case node.Style&yaml.LiteralStyle != 0:
		return typeBlockLiteral
	case node.Style&yaml.FoldedStyle != 0:
		return typeBlockFolded
	}
	return typePlain
}
