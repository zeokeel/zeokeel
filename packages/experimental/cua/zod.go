// Go-only: the subset of zod v4.6.6 (DSH's `zod` dependency) the CUA host
// uses — parsing with zod's issue shapes and English messages, and
// `z.toJSONSchema` output for model tool parameters and the generated native
// request schema. The schemas themselves are declared in protocol.go exactly
// as DSH declares them; zod_golden_test.go pins both outputs against the
// published package.

package cua

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// undefined is the absent value (a missing object key or tuple slot).
type undefinedValue struct{}

var undefined any = undefinedValue{}

const maxSafeInteger = 9007199254740991

// ZodIssue is one zod issue: code, path, message and the code's details.
type ZodIssue struct {
	Code     string
	Path     []any
	Message  string
	Expected string
	// Errors are an `invalid_union`'s per-option issues.
	Errors [][]ZodIssue
	// Note is an `invalid_union`'s discriminator note.
	Note string
	// Values are an `invalid_value`'s accepted values.
	Values []any
	// Keys are an `unrecognized_keys` issue's keys.
	Keys []string
	// Origin, Minimum, Maximum and Inclusive describe size issues.
	Origin    string
	Minimum   any
	Maximum   any
	Inclusive bool
	Format    string
	Pattern   string
	Divisor   float64
	Input     any
}

// ZodError is a failed parse (zod `ZodError`): its message is the issues as
// zod formats them.
type ZodError struct {
	Issues []ZodIssue
}

func (e *ZodError) Error() string { return formatIssues(e.Issues) }

// zodSchema is one schema node.
type zodSchema interface {
	// parse validates value at path; the output strips unknown object keys
	// and applies defaults.
	parse(value any, path []any) (any, []ZodIssue)
	// json writes the node's JSON Schema fields into out.
	json(out *jsonObject, ctx *jsonContext)
	// optional reports whether an absent value is accepted (zod `optout`).
	optional() bool
}

// zParse runs schema over value.
func zParse(schema zodSchema, value any) (any, error) {
	out, issues := schema.parse(value, nil)
	if len(issues) > 0 {
		return nil, &ZodError{Issues: issues}
	}
	return out, nil
}

// zParseJSON decodes raw JSON and parses it.
func zParseJSON(schema zodSchema, raw []byte) (any, error) {
	value, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	return zParse(schema, value)
}

// decodeJSON decodes one JSON value preserving object key order.
func decodeJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := decodeOrdered(decoder)
	if err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, fmt.Errorf("unexpected data after JSON value")
	}
	if _, err := decoder.Token(); err == nil {
		return nil, fmt.Errorf("unexpected data after JSON value")
	}
	return value, nil
}

func decodeOrdered(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			object := &jsonObject{}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyToken.(string)
				value, err := decodeOrdered(decoder)
				if err != nil {
					return nil, err
				}
				object.Set(key, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return object, nil
		case '[':
			list := []any{}
			for decoder.More() {
				value, err := decodeOrdered(decoder)
				if err != nil {
					return nil, err
				}
				list = append(list, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
		return nil, fmt.Errorf("unexpected delimiter %v", t)
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	default:
		return token, nil
	}
}

// jsonObject is an insertion-ordered JSON object (a JS object's key order).
type jsonObject struct {
	keys   []string
	values map[string]any
}

func newObject(pairs ...any) *jsonObject {
	o := &jsonObject{}
	for i := 0; i+1 < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

// Set assigns key, keeping its position when present.
func (o *jsonObject) Set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Get reads key.
func (o *jsonObject) Get(key string) (any, bool) {
	if o == nil || o.values == nil {
		return nil, false
	}
	v, ok := o.values[key]
	return v, ok
}

// Has reports key presence.
func (o *jsonObject) Has(key string) bool { _, ok := o.Get(key); return ok }

// Delete removes key.
func (o *jsonObject) Delete(key string) {
	if o == nil || o.values == nil {
		return
	}
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

// Keys returns the keys in order.
func (o *jsonObject) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string(nil), o.keys...)
}

// Len is the key count.
func (o *jsonObject) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Clone copies the object shallowly.
func (o *jsonObject) Clone() *jsonObject {
	c := &jsonObject{}
	for _, k := range o.Keys() {
		c.Set(k, o.values[k])
	}
	return c
}

// MarshalJSON writes the object in key order with JSON.stringify escaping.
func (o *jsonObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJS(&buf, o); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnmarshalJSON reads an object preserving key order.
func (o *jsonObject) UnmarshalJSON(raw []byte) error {
	value, err := decodeJSON(raw)
	if err != nil {
		return err
	}
	object, ok := value.(*jsonObject)
	if !ok {
		return fmt.Errorf("expected a JSON object")
	}
	*o = *object
	return nil
}

// stringifyJS is JSON.stringify for decoded values.
func stringifyJS(value any) string {
	var buf bytes.Buffer
	if err := writeJS(&buf, value); err != nil {
		return "null"
	}
	return buf.String()
}

// writeJS writes value as JSON.stringify does (no HTML escaping).
func writeJS(buf *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		buf.WriteString("null")
	case undefinedValue:
		buf.WriteString("null")
	case *jsonObject:
		buf.WriteByte('{')
		first := true
		for _, k := range v.Keys() {
			item := v.values[k]
			if _, skip := item.(undefinedValue); skip {
				continue
			}
			if !first {
				buf.WriteByte(',')
			}
			first = false
			writeJSString(buf, k)
			buf.WriteByte(':')
			if err := writeJS(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJS(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case string:
		writeJSString(buf, v)
	case float64:
		buf.WriteString(jsNumber(v))
	case int:
		buf.WriteString(strconv.Itoa(v))
	case bool:
		buf.WriteString(strconv.FormatBool(v))
	case json.RawMessage:
		buf.Write(v)
	default:
		encoder := json.NewEncoder(buf)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(v); err != nil {
			return err
		}
		buf.Truncate(buf.Len() - 1)
	}
	return nil
}

func writeJSString(buf *bytes.Buffer, s string) {
	encoder := json.NewEncoder(buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(s)
	buf.Truncate(buf.Len() - 1)
}

// jsNumber formats a number as JavaScript's String(number).
func jsNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	abs := math.Abs(f)
	if abs >= 1e21 || abs < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(s, "e")
		exp, _ := strconv.Atoi(exponent)
		sign := "+"
		if exp < 0 {
			sign = "-"
			exp = -exp
		}
		return mantissa + "e" + sign + strconv.Itoa(exp)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// toPlain converts decoded values to encoding/json-friendly values.
func toPlain(value any) any {
	switch v := value.(type) {
	case *jsonObject:
		out := make(map[string]any, v.Len())
		for _, k := range v.Keys() {
			if _, skip := v.values[k].(undefinedValue); skip {
				continue
			}
			out[k] = toPlain(v.values[k])
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toPlain(item)
		}
		return out
	default:
		return v
	}
}

// fromPlain converts encoding/json-decoded values (maps sorted by key) to
// the ordered representation.
func fromPlain(value any) any {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		o := &jsonObject{}
		for _, k := range keys {
			o.Set(k, fromPlain(v[k]))
		}
		return o
	case *jsonObject:
		return v
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = fromPlain(item)
		}
		return out
	case []string:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	case json.RawMessage:
		decoded, err := decodeJSON(v)
		if err != nil {
			return nil
		}
		return decoded
	default:
		return v
	}
}

// ---- issue formatting (zod v4 English locale) ----

func parsedType(value any) string {
	switch v := value.(type) {
	case undefinedValue:
		return "undefined"
	case nil:
		return "null"
	case string:
		return "string"
	case float64:
		if math.IsNaN(v) {
			return "nan"
		}
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case *jsonObject:
		return "object"
	default:
		return "object"
	}
}

func typeName(t string, input any) string {
	if t == "number" {
		if f, ok := input.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
			if math.IsNaN(f) {
				return "NaN"
			}
			return jsNumber(f)
		}
	}
	if t == "nan" {
		return "NaN"
	}
	return t
}

func stringifyPrimitive(value any) string {
	if s, ok := value.(string); ok {
		return strconv.Quote(s)
	}
	return jsString(value)
}

func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case undefinedValue:
		return "undefined"
	case float64:
		return jsNumber(v)
	case int:
		return strconv.Itoa(v)
	case bool:
		return strconv.FormatBool(v)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func joinValues(values []any, sep string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = stringifyPrimitive(v)
	}
	return strings.Join(parts, sep)
}

func numberText(value any) string { return jsString(value) }

func issueMessage(issue ZodIssue) string {
	switch issue.Code {
	case "invalid_type":
		return fmt.Sprintf("Invalid input: expected %s, received %s", typeName(issue.Expected, nil), typeName(parsedType(issue.Input), issue.Input))
	case "invalid_value":
		if len(issue.Values) == 1 {
			return "Invalid input: expected " + stringifyPrimitive(issue.Values[0])
		}
		return "Invalid option: expected one of " + joinValues(issue.Values, "|")
	case "too_big":
		adj := "<"
		if issue.Inclusive {
			adj = "<="
		}
		if unit := sizingUnit(issue.Origin); unit != "" {
			return fmt.Sprintf("Too big: expected %s to have %s%s %s", issue.Origin, adj, numberText(issue.Maximum), unit)
		}
		return fmt.Sprintf("Too big: expected %s to be %s%s", issue.Origin, adj, numberText(issue.Maximum))
	case "too_small":
		adj := ">"
		if issue.Inclusive {
			adj = ">="
		}
		if unit := sizingUnit(issue.Origin); unit != "" {
			return fmt.Sprintf("Too small: expected %s to have %s%s %s", issue.Origin, adj, numberText(issue.Minimum), unit)
		}
		return fmt.Sprintf("Too small: expected %s to be %s%s", issue.Origin, adj, numberText(issue.Minimum))
	case "invalid_format":
		if issue.Format == "regex" {
			return "Invalid string: must match pattern " + issue.Pattern
		}
		return "Invalid " + issue.Format
	case "not_multiple_of":
		return "Invalid number: must be a multiple of " + jsNumber(issue.Divisor)
	case "unrecognized_keys":
		values := make([]any, len(issue.Keys))
		for i, k := range issue.Keys {
			values[i] = k
		}
		plural := ""
		if len(issue.Keys) > 1 {
			plural = "s"
		}
		return "Unrecognized key" + plural + ": " + joinValues(values, ", ")
	case "invalid_union":
		return "Invalid input"
	case "invalid_key":
		return "Invalid key in " + issue.Origin
	case "invalid_element":
		return "Invalid value in " + issue.Origin
	default:
		return "Invalid input"
	}
}

func sizingUnit(origin string) string {
	switch origin {
	case "string":
		return "characters"
	case "array", "set":
		return "items"
	}
	return ""
}

func issue(code string, path []any, input any, fill func(*ZodIssue)) ZodIssue {
	i := ZodIssue{Code: code, Path: append([]any(nil), path...), Input: input}
	if fill != nil {
		fill(&i)
	}
	if i.Message == "" {
		i.Message = issueMessage(i)
	}
	return i
}

func invalidType(expected string, path []any, input any) ZodIssue {
	return issue("invalid_type", path, input, func(i *ZodIssue) { i.Expected = expected })
}

// formatIssues renders issues as ZodError's message (JSON, two-space indent).
func formatIssues(issues []ZodIssue) string {
	list := make([]any, len(issues))
	for i, item := range issues {
		list[i] = issueJSON(item)
	}
	raw, _ := json.MarshalIndent(toPlainOrdered(list), "", "  ")
	return string(raw)
}

// orderedJSON keeps the zod issue key order when indenting.
type orderedJSON struct{ o *jsonObject }

func (o orderedJSON) MarshalJSON() ([]byte, error) { return o.o.MarshalJSON() }

func toPlainOrdered(value any) any {
	switch v := value.(type) {
	case *jsonObject:
		return orderedJSON{v}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toPlainOrdered(item)
		}
		return out
	default:
		return v
	}
}

func issueJSON(i ZodIssue) *jsonObject {
	o := &jsonObject{}
	switch i.Code {
	case "invalid_type":
		o.Set("expected", i.Expected)
	case "too_big":
		o.Set("origin", i.Origin)
		o.Set("code", i.Code)
		o.Set("maximum", i.Maximum)
		o.Set("inclusive", i.Inclusive)
	case "too_small":
		o.Set("origin", i.Origin)
		o.Set("code", i.Code)
		o.Set("minimum", i.Minimum)
		o.Set("inclusive", i.Inclusive)
	case "invalid_value":
		o.Set("code", i.Code)
		o.Set("values", append([]any{}, i.Values...))
	case "invalid_format":
		o.Set("origin", "string")
		o.Set("code", i.Code)
		o.Set("format", i.Format)
		if i.Pattern != "" {
			o.Set("pattern", i.Pattern)
		}
	case "unrecognized_keys":
		o.Set("code", i.Code)
		keys := make([]any, len(i.Keys))
		for n, k := range i.Keys {
			keys[n] = k
		}
		o.Set("keys", keys)
	case "invalid_union":
		o.Set("code", i.Code)
		errors := make([]any, len(i.Errors))
		for n, list := range i.Errors {
			inner := make([]any, len(list))
			for m, nested := range list {
				inner[m] = issueJSON(nested)
			}
			errors[n] = inner
		}
		o.Set("errors", errors)
		if i.Note != "" {
			o.Set("note", i.Note)
		}
	}
	o.Set("code", i.Code)
	path := make([]any, len(i.Path))
	for n, p := range i.Path {
		if k, ok := p.(int); ok {
			path[n] = float64(k)
		} else {
			path[n] = p
		}
	}
	o.Set("path", path)
	o.Set("message", i.Message)
	return o
}

func appendPath(path []any, key any) []any {
	out := make([]any, len(path), len(path)+1)
	copy(out, path)
	return append(out, key)
}

// ---- JSON Schema generation ----

// jsonContext collects shared definitions of one toJSONSchema call.
type jsonContext struct {
	defs *jsonObject
}

// toJSONSchema is `z.toJSONSchema(schema)` (draft 2020-12, output io).
func toJSONSchema(schema zodSchema) *jsonObject {
	ctx := &jsonContext{}
	body := &jsonObject{}
	schema.json(body, ctx)
	out := newObject("$schema", "https://json-schema.org/draft/2020-12/schema")
	for _, k := range body.Keys() {
		v, _ := body.Get(k)
		out.Set(k, v)
	}
	if ctx.defs != nil {
		out.Set("$defs", ctx.defs)
	}
	return out
}

func nodeJSON(schema zodSchema, ctx *jsonContext) *jsonObject {
	out := &jsonObject{}
	schema.json(out, ctx)
	return out
}

// ---- schema nodes ----

type described struct{ description string }

func (d described) writeDescription(out *jsonObject) {
	if d.description != "" {
		out.Set("description", d.description)
	}
}

type zString struct {
	described
	min     *int
	max     *int
	regex   *regexp.Regexp
	pattern string
	// canonicalBase64 is the image data refinement.
	refine func(string) string
}

func zStr() *zString { return &zString{} }

func (s *zString) Min(n int) *zString { c := *s; c.min = &n; return &c }
func (s *zString) Max(n int) *zString { c := *s; c.max = &n; return &c }
func (s *zString) Regex(pattern string) *zString {
	c := *s
	c.pattern = pattern
	c.regex = regexp.MustCompile(pattern)
	return &c
}
func (s *zString) Describe(text string) *zString { c := *s; c.description = text; return &c }
func (s *zString) Refine(check func(string) string) *zString {
	c := *s
	c.refine = check
	return &c
}
func (s *zString) optional() bool { return false }

func (s *zString) parse(value any, path []any) (any, []ZodIssue) {
	text, ok := value.(string)
	if !ok {
		return nil, []ZodIssue{invalidType("string", path, value)}
	}
	var issues []ZodIssue
	length := len([]rune(text))
	if utf16Len := utf16Length(text); utf16Len != length {
		length = utf16Len
	}
	if s.min != nil && length < *s.min {
		issues = append(issues, issue("too_small", path, value, func(i *ZodIssue) {
			i.Origin, i.Minimum, i.Inclusive = "string", float64(*s.min), true
		}))
	}
	if s.max != nil && length > *s.max {
		issues = append(issues, issue("too_big", path, value, func(i *ZodIssue) {
			i.Origin, i.Maximum, i.Inclusive = "string", float64(*s.max), true
		}))
	}
	if s.regex != nil && !s.regex.MatchString(text) {
		issues = append(issues, issue("invalid_format", path, value, func(i *ZodIssue) {
			i.Format, i.Pattern = "regex", "/"+s.pattern+"/"
		}))
	}
	if len(issues) == 0 && s.refine != nil {
		if message := s.refine(text); message != "" {
			issues = append(issues, issue("custom", path, value, func(i *ZodIssue) { i.Message = message }))
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return text, nil
}

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func (s *zString) json(out *jsonObject, _ *jsonContext) {
	out.Set("type", "string")
	if s.min != nil {
		out.Set("minLength", float64(*s.min))
	}
	if s.max != nil {
		out.Set("maxLength", float64(*s.max))
	}
	if s.regex != nil {
		out.Set("pattern", s.pattern)
	}
	s.writeDescription(out)
}

type zNumber struct {
	described
	isInt        bool
	min, max     *float64
	exMin, exMax *float64
	multipleOf   *float64
}

func zNum() *zNumber { return &zNumber{} }

func (n *zNumber) Int() *zNumber { c := *n; c.isInt = true; return &c }
func (n *zNumber) Min(v float64) *zNumber {
	c := *n
	c.min = &v
	return &c
}
func (n *zNumber) Max(v float64) *zNumber {
	c := *n
	c.max = &v
	return &c
}
func (n *zNumber) Positive() *zNumber {
	c := *n
	zero := 0.0
	c.exMin = &zero
	return &c
}
func (n *zNumber) Nonnegative() *zNumber { return n.Min(0) }
func (n *zNumber) MultipleOf(v float64) *zNumber {
	c := *n
	c.multipleOf = &v
	return &c
}
func (n *zNumber) Describe(text string) *zNumber { c := *n; c.description = text; return &c }
func (n *zNumber) optional() bool                { return false }

func (n *zNumber) parse(value any, path []any) (any, []ZodIssue) {
	f, ok := value.(float64)
	if !ok || math.IsNaN(f) {
		return nil, []ZodIssue{invalidType("number", path, value)}
	}
	if math.IsInf(f, 0) {
		return nil, []ZodIssue{invalidType("number", path, value)}
	}
	var issues []ZodIssue
	if n.isInt {
		if f != math.Trunc(f) {
			return nil, []ZodIssue{invalidType("int", path, value)}
		}
		if f > maxSafeInteger {
			issues = append(issues, issue("too_big", path, value, func(i *ZodIssue) {
				i.Origin, i.Maximum, i.Inclusive = "number", float64(maxSafeInteger), true
			}))
		}
		if f < -maxSafeInteger {
			issues = append(issues, issue("too_small", path, value, func(i *ZodIssue) {
				i.Origin, i.Minimum, i.Inclusive = "number", float64(-maxSafeInteger), true
			}))
		}
	}
	if n.exMin != nil && !(f > *n.exMin) {
		issues = append(issues, issue("too_small", path, value, func(i *ZodIssue) {
			i.Origin, i.Minimum, i.Inclusive = "number", *n.exMin, false
		}))
	}
	if n.min != nil && f < *n.min {
		issues = append(issues, issue("too_small", path, value, func(i *ZodIssue) {
			i.Origin, i.Minimum, i.Inclusive = "number", *n.min, true
		}))
	}
	if n.max != nil && f > *n.max {
		issues = append(issues, issue("too_big", path, value, func(i *ZodIssue) {
			i.Origin, i.Maximum, i.Inclusive = "number", *n.max, true
		}))
	}
	if n.multipleOf != nil && math.Mod(f, *n.multipleOf) != 0 {
		issues = append(issues, issue("not_multiple_of", path, value, func(i *ZodIssue) { i.Divisor = *n.multipleOf }))
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return f, nil
}

func (n *zNumber) json(out *jsonObject, _ *jsonContext) {
	if n.isInt {
		out.Set("type", "integer")
	} else {
		out.Set("type", "number")
	}
	var minimum, maximum *float64
	if n.isInt {
		lo, hi := float64(-maxSafeInteger), float64(maxSafeInteger)
		minimum, maximum = &lo, &hi
	}
	if n.min != nil && (minimum == nil || *n.min > *minimum) {
		minimum = n.min
	}
	if n.max != nil && (maximum == nil || *n.max < *maximum) {
		maximum = n.max
	}
	exMinUsed := n.exMin != nil && (minimum == nil || *n.exMin >= *minimum)
	exMaxUsed := n.exMax != nil && (maximum == nil || *n.exMax <= *maximum)
	if exMinUsed {
		out.Set("exclusiveMinimum", *n.exMin)
	} else if minimum != nil {
		out.Set("minimum", *minimum)
	}
	if exMaxUsed {
		out.Set("exclusiveMaximum", *n.exMax)
	} else if maximum != nil {
		out.Set("maximum", *maximum)
	}
	if n.multipleOf != nil {
		out.Set("multipleOf", *n.multipleOf)
	}
	n.writeDescription(out)
}

type zBoolean struct{ described }

func zBool() *zBoolean                             { return &zBoolean{} }
func (b *zBoolean) Describe(text string) *zBoolean { c := *b; c.description = text; return &c }
func (b *zBoolean) optional() bool                 { return false }
func (b *zBoolean) json(out *jsonObject, _ *jsonContext) {
	out.Set("type", "boolean")
	b.writeDescription(out)
}
func (b *zBoolean) parse(value any, path []any) (any, []ZodIssue) {
	if v, ok := value.(bool); ok {
		return v, nil
	}
	return nil, []ZodIssue{invalidType("boolean", path, value)}
}

type zLiteral struct {
	described
	value any
}

func zLit(value any) *zLiteral {
	if n, ok := value.(int); ok {
		value = float64(n)
	}
	return &zLiteral{value: value}
}
func (l *zLiteral) Describe(text string) *zLiteral { c := *l; c.description = text; return &c }
func (l *zLiteral) optional() bool                 { return false }
func (l *zLiteral) parse(value any, path []any) (any, []ZodIssue) {
	if value == l.value {
		return value, nil
	}
	return nil, []ZodIssue{issue("invalid_value", path, value, func(i *ZodIssue) { i.Values = []any{l.value} })}
}
func (l *zLiteral) json(out *jsonObject, _ *jsonContext) {
	switch l.value.(type) {
	case string:
		out.Set("type", "string")
	case float64:
		out.Set("type", "number")
	case bool:
		out.Set("type", "boolean")
	case nil:
		out.Set("type", "null")
	}
	out.Set("const", l.value)
	l.writeDescription(out)
}

type zEnumSchema struct {
	described
	values []string
}

func zEnum(values ...string) *zEnumSchema { return &zEnumSchema{values: values} }
func (e *zEnumSchema) optional() bool     { return false }
func (e *zEnumSchema) parse(value any, path []any) (any, []ZodIssue) {
	if s, ok := value.(string); ok {
		for _, v := range e.values {
			if v == s {
				return s, nil
			}
		}
	}
	values := make([]any, len(e.values))
	for i, v := range e.values {
		values[i] = v
	}
	return nil, []ZodIssue{issue("invalid_value", path, value, func(i *ZodIssue) { i.Values = values })}
}
func (e *zEnumSchema) json(out *jsonObject, _ *jsonContext) {
	out.Set("type", "string")
	values := make([]any, len(e.values))
	for i, v := range e.values {
		values[i] = v
	}
	out.Set("enum", values)
	e.writeDescription(out)
}

// zOptionalSchema accepts an absent value; a description on the wrapper
// precedes the inner fields, as zod's reference flattening writes it.
type zOptionalSchema struct {
	described
	inner zodSchema
}

func zOptional(inner zodSchema) *zOptionalSchema { return &zOptionalSchema{inner: inner} }
func (o *zOptionalSchema) Describe(text string) *zOptionalSchema {
	c := *o
	c.description = text
	return &c
}
func (o *zOptionalSchema) optional() bool { return true }
func (o *zOptionalSchema) parse(value any, path []any) (any, []ZodIssue) {
	if _, absent := value.(undefinedValue); absent {
		return undefined, nil
	}
	return o.inner.parse(value, path)
}
func (o *zOptionalSchema) json(out *jsonObject, ctx *jsonContext) {
	o.writeDescription(out)
	inner := nodeJSON(o.inner, ctx)
	for _, k := range inner.Keys() {
		v, _ := inner.Get(k)
		out.Set(k, v)
	}
}

type zNullableSchema struct{ inner zodSchema }

func zNullable(inner zodSchema) *zNullableSchema { return &zNullableSchema{inner: inner} }
func (n *zNullableSchema) optional() bool        { return n.inner.optional() }
func (n *zNullableSchema) parse(value any, path []any) (any, []ZodIssue) {
	if value == nil {
		return nil, nil
	}
	return n.inner.parse(value, path)
}
func (n *zNullableSchema) json(out *jsonObject, ctx *jsonContext) {
	inner := nodeJSON(n.inner, ctx)
	if inner.Len() == 1 {
		if t, ok := inner.Get("type"); ok {
			if s, ok := t.(string); ok {
				out.Set("type", []any{s, "null"})
				return
			}
		}
	}
	out.Set("anyOf", []any{inner, newObject("type", "null")})
}

type zDefaultSchema struct {
	inner zodSchema
	value any
}

func zDefault(inner zodSchema, value any) *zDefaultSchema { return &zDefaultSchema{inner, value} }
func (d *zDefaultSchema) optional() bool                  { return true }
func (d *zDefaultSchema) parse(value any, path []any) (any, []ZodIssue) {
	if _, absent := value.(undefinedValue); absent {
		return d.value, nil
	}
	return d.inner.parse(value, path)
}
func (d *zDefaultSchema) json(out *jsonObject, ctx *jsonContext) {
	d.inner.json(out, ctx)
	out.Set("default", d.value)
}

type zArraySchema struct {
	described
	element zodSchema
}

func zArray(element zodSchema) *zArraySchema { return &zArraySchema{element: element} }
func (a *zArraySchema) optional() bool       { return false }
func (a *zArraySchema) parse(value any, path []any) (any, []ZodIssue) {
	list, ok := value.([]any)
	if !ok {
		return nil, []ZodIssue{invalidType("array", path, value)}
	}
	out := make([]any, len(list))
	var issues []ZodIssue
	for i, item := range list {
		parsed, nested := a.element.parse(item, appendPath(path, i))
		issues = append(issues, nested...)
		out[i] = parsed
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return out, nil
}
func (a *zArraySchema) json(out *jsonObject, ctx *jsonContext) {
	out.Set("type", "array")
	out.Set("items", nodeJSON(a.element, ctx))
	a.writeDescription(out)
}

type zField struct {
	key    string
	schema zodSchema
}

// zObjectSchema is `z.object(shape)`; strict rejects unknown keys, loose
// keeps them, otherwise they are stripped.
type zObjectSchema struct {
	described
	fields []zField
	strict bool
	loose  bool
	refine func(*jsonObject) []string
}

func zObject(pairs ...any) *zObjectSchema {
	o := &zObjectSchema{}
	for i := 0; i+1 < len(pairs); i += 2 {
		o.fields = append(o.fields, zField{pairs[i].(string), pairs[i+1].(zodSchema)})
	}
	return o
}

// Strict is `.strict()`.
func (o *zObjectSchema) Strict() *zObjectSchema { c := *o; c.strict = true; return &c }

// Loose is `.loose()`.
func (o *zObjectSchema) Loose() *zObjectSchema { c := *o; c.loose = true; return &c }

// Extend is `.extend(shape)`: replaced keys keep their position.
func (o *zObjectSchema) Extend(pairs ...any) *zObjectSchema {
	c := *o
	c.fields = append([]zField(nil), o.fields...)
	for i := 0; i+1 < len(pairs); i += 2 {
		key, schema := pairs[i].(string), pairs[i+1].(zodSchema)
		replaced := false
		for n := range c.fields {
			if c.fields[n].key == key {
				c.fields[n].schema = schema
				replaced = true
			}
		}
		if !replaced {
			c.fields = append(c.fields, zField{key, schema})
		}
	}
	return &c
}

// Shape returns the field list as extend pairs.
func (o *zObjectSchema) Shape() []any {
	out := make([]any, 0, len(o.fields)*2)
	for _, f := range o.fields {
		out = append(out, f.key, f.schema)
	}
	return out
}

func (o *zObjectSchema) field(key string) zodSchema {
	for _, f := range o.fields {
		if f.key == key {
			return f.schema
		}
	}
	return nil
}

func (o *zObjectSchema) optional() bool { return false }
func (o *zObjectSchema) parse(value any, path []any) (any, []ZodIssue) {
	object, ok := value.(*jsonObject)
	if !ok {
		return nil, []ZodIssue{invalidType("object", path, value)}
	}
	out := &jsonObject{}
	var issues []ZodIssue
	known := map[string]bool{}
	for _, f := range o.fields {
		known[f.key] = true
		item, present := object.Get(f.key)
		if !present {
			item = undefined
		}
		parsed, nested := f.schema.parse(item, appendPath(path, f.key))
		issues = append(issues, nested...)
		if len(nested) == 0 {
			if _, absent := parsed.(undefinedValue); !absent || present {
				if _, absent := parsed.(undefinedValue); !absent {
					out.Set(f.key, parsed)
				}
			}
		}
	}
	var unknown []string
	for _, k := range object.Keys() {
		if known[k] {
			continue
		}
		if o.strict {
			unknown = append(unknown, k)
		} else if o.loose {
			v, _ := object.Get(k)
			out.Set(k, v)
		}
	}
	if len(unknown) > 0 {
		issues = append(issues, issue("unrecognized_keys", path, value, func(i *ZodIssue) { i.Keys = unknown }))
	}
	if len(issues) > 0 {
		return nil, issues
	}
	if o.refine != nil {
		for _, message := range o.refine(out) {
			issues = append(issues, issue("custom", path, value, func(i *ZodIssue) { i.Message = message }))
		}
		if len(issues) > 0 {
			return nil, issues
		}
	}
	return out, nil
}
func (o *zObjectSchema) json(out *jsonObject, ctx *jsonContext) {
	out.Set("type", "object")
	properties := &jsonObject{}
	var required []any
	for _, f := range o.fields {
		properties.Set(f.key, nodeJSON(f.schema, ctx))
		if !f.schema.optional() {
			required = append(required, f.key)
		}
	}
	out.Set("properties", properties)
	if len(required) > 0 {
		out.Set("required", required)
	}
	if o.loose {
		out.Set("additionalProperties", map[string]any{})
	} else {
		out.Set("additionalProperties", false)
	}
	o.writeDescription(out)
}

// zUnionSchema is `z.union(options)`.
type zUnionSchema struct {
	options []zodSchema
}

func zUnion(options ...zodSchema) *zUnionSchema { return &zUnionSchema{options: options} }
func (u *zUnionSchema) optional() bool {
	for _, option := range u.options {
		if option.optional() {
			return true
		}
	}
	return false
}
func (u *zUnionSchema) parse(value any, path []any) (any, []ZodIssue) {
	var failures [][]ZodIssue
	for _, option := range u.options {
		out, issues := option.parse(value, path)
		if len(issues) == 0 {
			return out, nil
		}
		failures = append(failures, relativeIssues(issues, path))
	}
	return nil, []ZodIssue{issue("invalid_union", path, value, func(i *ZodIssue) { i.Errors = failures })}
}
func (u *zUnionSchema) json(out *jsonObject, ctx *jsonContext) {
	options := make([]any, len(u.options))
	for i, option := range u.options {
		options[i] = nodeJSON(option, ctx)
	}
	out.Set("anyOf", options)
}

// relativeIssues strips the union's own path from nested option issues, as
// zod reports them relative to the union.
func relativeIssues(issues []ZodIssue, base []any) []ZodIssue {
	out := make([]ZodIssue, len(issues))
	for i, item := range issues {
		item.Path = append([]any(nil), item.Path[min(len(base), len(item.Path)):]...)
		out[i] = item
	}
	return out
}

// zDiscriminated is `z.discriminatedUnion(key, options)`.
type zDiscriminated struct {
	key     string
	options []*zObjectSchema
}

func zDiscriminatedUnion(key string, options ...*zObjectSchema) *zDiscriminated {
	return &zDiscriminated{key: key, options: options}
}
func (d *zDiscriminated) optional() bool { return false }
func (d *zDiscriminated) option(value any) *zObjectSchema {
	for _, option := range d.options {
		if literal, ok := option.field(d.key).(*zLiteral); ok && literal.value == value {
			return option
		}
	}
	return nil
}
func (d *zDiscriminated) parse(value any, path []any) (any, []ZodIssue) {
	object, ok := value.(*jsonObject)
	if !ok {
		return nil, []ZodIssue{invalidType("object", path, value)}
	}
	discriminator, _ := object.Get(d.key)
	option := d.option(discriminator)
	if option == nil {
		return nil, []ZodIssue{issue("invalid_union", appendPath(path, d.key), value, func(i *ZodIssue) {
			i.Errors = [][]ZodIssue{}
			i.Note = "No matching discriminator"
		})}
	}
	return option.parse(value, path)
}
func (d *zDiscriminated) json(out *jsonObject, ctx *jsonContext) {
	options := make([]any, len(d.options))
	for i, option := range d.options {
		options[i] = nodeJSON(option, ctx)
	}
	out.Set("oneOf", options)
}

// zJSONSchema is `z.json()`: any lossless JSON value.
type zJSONSchema struct{}

func zJSON() zJSONSchema           { return zJSONSchema{} }
func (zJSONSchema) optional() bool { return false }
func (zJSONSchema) parse(value any, path []any) (any, []ZodIssue) {
	if issues := jsonValueIssues(value, path); len(issues) > 0 {
		return nil, issues
	}
	return value, nil
}

func jsonValueIssues(value any, path []any) []ZodIssue {
	switch v := value.(type) {
	case nil, string, bool:
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return []ZodIssue{invalidType("number", path, value)}
		}
		return nil
	case []any:
		var issues []ZodIssue
		for i, item := range v {
			issues = append(issues, jsonValueIssues(item, appendPath(path, i))...)
		}
		return issues
	case *jsonObject:
		var issues []ZodIssue
		for _, k := range v.Keys() {
			item, _ := v.Get(k)
			issues = append(issues, jsonValueIssues(item, appendPath(path, k))...)
		}
		return issues
	default:
		return []ZodIssue{issue("invalid_union", path, value, func(i *ZodIssue) { i.Errors = [][]ZodIssue{} })}
	}
}

func (zJSONSchema) json(out *jsonObject, ctx *jsonContext) {
	const name = "__schema0"
	if ctx.defs == nil {
		ctx.defs = &jsonObject{}
	}
	if !ctx.defs.Has(name) {
		ref := newObject("$ref", "#/$defs/"+name)
		ctx.defs.Set(name, newObject("anyOf", []any{
			newObject("type", "string"), newObject("type", "number"), newObject("type", "boolean"), newObject("type", "null"),
			newObject("type", "array", "items", ref),
			newObject("type", "object", "propertyNames", newObject("type", "string"), "additionalProperties", ref),
		}))
	}
	out.Set("$ref", "#/$defs/"+name)
}

// zRecordSchema is `z.record(key, value)`.
type zRecordSchema struct {
	key   zodSchema
	value zodSchema
	// refine is an object-level refinement (message on failure).
	refine func(*jsonObject) string
}

func zRecord(key, value zodSchema) *zRecordSchema { return &zRecordSchema{key: key, value: value} }
func (r *zRecordSchema) optional() bool           { return false }
func (r *zRecordSchema) Refine(check func(*jsonObject) string) *zRecordSchema {
	c := *r
	c.refine = check
	return &c
}
func (r *zRecordSchema) parse(value any, path []any) (any, []ZodIssue) {
	object, ok := value.(*jsonObject)
	if !ok {
		return nil, []ZodIssue{invalidType("record", path, value)}
	}
	out := &jsonObject{}
	var issues []ZodIssue
	for _, k := range object.Keys() {
		if _, keyIssues := r.key.parse(k, appendPath(path, k)); len(keyIssues) > 0 {
			issues = append(issues, issue("invalid_key", appendPath(path, k), k, func(i *ZodIssue) { i.Origin = "record" }))
			continue
		}
		item, _ := object.Get(k)
		parsed, nested := r.value.parse(item, appendPath(path, k))
		issues = append(issues, nested...)
		out.Set(k, parsed)
	}
	if len(issues) > 0 {
		return nil, issues
	}
	if r.refine != nil {
		if message := r.refine(out); message != "" {
			return nil, []ZodIssue{issue("custom", path, value, func(i *ZodIssue) { i.Message = message })}
		}
	}
	return out, nil
}
func (r *zRecordSchema) json(out *jsonObject, ctx *jsonContext) {
	out.Set("type", "object")
	out.Set("propertyNames", nodeJSON(r.key, ctx))
	out.Set("additionalProperties", nodeJSON(r.value, ctx))
}

// zIntersectionSchema is `z.intersection(a, b)` over objects: both parse
// the same input and their outputs merge.
type zIntersectionSchema struct{ a, b zodSchema }

func zIntersection(a, b zodSchema) *zIntersectionSchema { return &zIntersectionSchema{a, b} }
func (s *zIntersectionSchema) optional() bool           { return false }
func (s *zIntersectionSchema) parse(value any, path []any) (any, []ZodIssue) {
	left, leftIssues := s.a.parse(value, path)
	right, rightIssues := s.b.parse(value, path)
	if issues := append(leftIssues, rightIssues...); len(issues) > 0 {
		return nil, issues
	}
	lo, lok := left.(*jsonObject)
	ro, rok := right.(*jsonObject)
	if !lok || !rok {
		return left, nil
	}
	merged := lo.Clone()
	for _, k := range ro.Keys() {
		v, _ := ro.Get(k)
		merged.Set(k, v)
	}
	return merged, nil
}
func (s *zIntersectionSchema) json(out *jsonObject, ctx *jsonContext) {
	out.Set("allOf", []any{nodeJSON(s.a, ctx), nodeJSON(s.b, ctx)})
}

// zTupleSchema is `z.tuple(items)`.
type zTupleSchema struct{ items []zodSchema }

func zTuple(items ...zodSchema) *zTupleSchema { return &zTupleSchema{items} }
func (t *zTupleSchema) optional() bool        { return false }
func (t *zTupleSchema) parse(value any, path []any) (any, []ZodIssue) {
	list, ok := value.([]any)
	if !ok {
		return nil, []ZodIssue{invalidType("tuple", path, value)}
	}
	if len(list) > len(t.items) {
		return nil, []ZodIssue{issue("too_big", path, value, func(i *ZodIssue) {
			i.Origin, i.Maximum, i.Inclusive = "array", float64(len(t.items)), true
		})}
	}
	if len(list) < len(t.items) {
		return nil, []ZodIssue{issue("too_small", path, value, func(i *ZodIssue) {
			i.Origin, i.Minimum, i.Inclusive = "array", float64(len(t.items)), true
		})}
	}
	var issues []ZodIssue
	for i, item := range t.items {
		_, nested := item.parse(list[i], appendPath(path, i))
		issues = append(issues, nested...)
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return list, nil
}
func (t *zTupleSchema) json(out *jsonObject, ctx *jsonContext) {
	out.Set("type", "array")
	items := make([]any, len(t.items))
	for i, item := range t.items {
		items[i] = nodeJSON(item, ctx)
	}
	out.Set("prefixItems", items)
}

// canonicalBase64 reports whether value is canonical standard base64.
func canonicalBase64(value string) bool {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		// Node's decoder is lenient; re-encoding still has to match exactly.
		return false
	}
	return base64.StdEncoding.EncodeToString(decoded) == value
}
