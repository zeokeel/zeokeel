// Go-only helper: the subset of zod v4 that DSH Timeline uses to validate
// tool arguments, Session records, checkpoints and projection state. Parsing
// works on ordered JSON values and yields zod's output (trimmed strings,
// defaults, shape-ordered objects, unknown keys stripped or rejected).

package timeline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// zIssue is the first zod issue: its path and message.
type zIssue struct {
	Path    []any
	Message string
}

func (i *zIssue) Error() string {
	if len(i.Path) == 0 {
		return i.Message
	}
	return fmt.Sprintf("%s at %s", i.Message, zPath(i.Path))
}

func zPath(path []any) string {
	parts := make([]string, len(path))
	for index, part := range path {
		parts[index] = fmt.Sprint(part)
	}
	return strings.Join(parts, ".")
}

type zAbsentType struct{}

// zAbsent is a missing object member (`undefined`).
var zAbsent = &zAbsentType{}

type zType interface {
	parse(value any, path []any) (any, *zIssue)
}

func with(path []any, key any) []any {
	next := make([]any, len(path)+1)
	copy(next, path)
	next[len(path)] = key
	return next
}

func received(value any) string {
	switch v := value.(type) {
	case *zAbsentType:
		return "undefined"
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64:
		if math.IsNaN(v) {
			return "NaN"
		}
		return "number"
	case []any:
		return "array"
	case *sf.Object:
		return "object"
	}
	return fmt.Sprintf("%T", value)
}

func expected(kind string, value any, path []any) *zIssue {
	return &zIssue{Path: path, Message: fmt.Sprintf("Invalid input: expected %s, received %s", kind, received(value))}
}

type zString struct {
	trim     bool
	min, max int
	pattern  *regexp.Regexp
	uuid     bool
}

func zStr() *zString { return &zString{min: -1, max: -1} }

func (s *zString) Trim() *zString { c := *s; c.trim = true; return &c }
func (s *zString) Min(n int) *zString {
	c := *s
	c.min = n
	return &c
}
func (s *zString) Max(n int) *zString {
	c := *s
	c.max = n
	return &c
}
func (s *zString) Regex(pattern *regexp.Regexp) *zString {
	c := *s
	c.pattern = pattern
	return &c
}

var uuidPattern = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

func zUUID() *zString { s := zStr(); s.uuid = true; return s }

func (s *zString) parse(value any, path []any) (any, *zIssue) {
	text, ok := value.(string)
	if !ok {
		return nil, expected("string", value, path)
	}
	if s.trim {
		text = trimJS(text)
	}
	length := jsLen(text)
	if s.min >= 0 && length < s.min {
		return nil, &zIssue{Path: path, Message: fmt.Sprintf("Too small: expected string to have >=%d characters", s.min)}
	}
	if s.max >= 0 && length > s.max {
		return nil, &zIssue{Path: path, Message: fmt.Sprintf("Too big: expected string to have <=%d characters", s.max)}
	}
	if s.uuid && !uuidPattern.MatchString(text) {
		return nil, &zIssue{Path: path, Message: "Invalid UUID"}
	}
	if s.pattern != nil && !s.pattern.MatchString(text) {
		return nil, &zIssue{Path: path, Message: "Invalid string: must match pattern /" + s.pattern.String() + "/"}
	}
	return text, nil
}

type zNumber struct {
	integer                bool
	min, max               float64
	hasMin, hasMax, minExc bool
}

func zNum() *zNumber { return &zNumber{} }

func (n *zNumber) Int() *zNumber { c := *n; c.integer = true; return &c }
func (n *zNumber) Min(value float64) *zNumber {
	c := *n
	c.min, c.hasMin, c.minExc = value, true, false
	return &c
}
func (n *zNumber) Positive() *zNumber {
	c := *n
	c.min, c.hasMin, c.minExc = 0, true, true
	return &c
}
func (n *zNumber) Nonnegative() *zNumber { return n.Min(0) }
func (n *zNumber) Max(value float64) *zNumber {
	c := *n
	c.max, c.hasMax = value, true
	return &c
}

func formatNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func (n *zNumber) parse(value any, path []any) (any, *zIssue) {
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil, expected("number", value, path)
	}
	if n.integer && (number != math.Trunc(number) || math.Abs(number) > 1<<53-1) {
		return nil, &zIssue{Path: path, Message: "Invalid input: expected int, received number"}
	}
	if n.hasMin && (number < n.min || n.minExc && number == n.min) {
		operator := ">="
		if n.minExc {
			operator = ">"
		}
		return nil, &zIssue{Path: path, Message: "Too small: expected number to be " + operator + formatNumber(n.min)}
	}
	if n.hasMax && number > n.max {
		return nil, &zIssue{Path: path, Message: "Too big: expected number to be <=" + formatNumber(n.max)}
	}
	return number, nil
}

type zBoolType struct{}

func zBool() zType { return zBoolType{} }

func (zBoolType) parse(value any, path []any) (any, *zIssue) {
	if _, ok := value.(bool); !ok {
		return nil, expected("boolean", value, path)
	}
	return value, nil
}

type zEnumType struct{ values []string }

func zEnum(values ...string) *zEnumType { return &zEnumType{values: values} }

// Exclude is `enum.exclude([...])`.
func (e *zEnumType) Exclude(excluded ...string) *zEnumType {
	var values []string
	for _, value := range e.values {
		keep := true
		for _, item := range excluded {
			keep = keep && item != value
		}
		if keep {
			values = append(values, value)
		}
	}
	return &zEnumType{values: values}
}

func (e *zEnumType) parse(value any, path []any) (any, *zIssue) {
	text, ok := value.(string)
	if ok {
		for _, item := range e.values {
			if item == text {
				return text, nil
			}
		}
	}
	quoted := make([]string, len(e.values))
	for index, item := range e.values {
		quoted[index] = strconv.Quote(item)
	}
	return nil, &zIssue{Path: path, Message: "Invalid option: expected one of " + strings.Join(quoted, "|")}
}

type zLiteralType struct{ value any }

func zLiteral(value any) zType { return zLiteralType{value: value} }

func (l zLiteralType) parse(value any, path []any) (any, *zIssue) {
	if value != l.value {
		return nil, &zIssue{Path: path, Message: "Invalid input: expected " + sf.Stringify(l.value)}
	}
	return value, nil
}

type zOptionalType struct{ inner zType }

func zOptional(inner zType) zType { return zOptionalType{inner: inner} }

func (o zOptionalType) parse(value any, path []any) (any, *zIssue) {
	if value == zAbsent {
		return zAbsent, nil
	}
	return o.inner.parse(value, path)
}

type zNullableType struct{ inner zType }

func zNullable(inner zType) zType { return zNullableType{inner: inner} }

func (n zNullableType) parse(value any, path []any) (any, *zIssue) {
	if value == nil {
		return nil, nil
	}
	return n.inner.parse(value, path)
}

type zDefaultType struct {
	inner zType
	value func() any
}

func zDefault(inner zType, value func() any) zType { return zDefaultType{inner: inner, value: value} }

func (d zDefaultType) parse(value any, path []any) (any, *zIssue) {
	if value == zAbsent {
		return d.value(), nil
	}
	return d.inner.parse(value, path)
}

type zField struct {
	name string
	t    zType
}

type zObjectType struct {
	fields []zField
	strict bool
	refine []zRefinement
}

type zRefinement struct {
	check   func(*sf.Object) bool
	message string
}

func zObject(fields ...zField) *zObjectType { return &zObjectType{fields: fields} }

func zF(name string, t zType) zField { return zField{name: name, t: t} }

// Strict is `.strict()`.
func (o *zObjectType) Strict() *zObjectType { c := *o; c.strict = true; return &c }

// Extend is `.extend({...})`: replaced fields keep their position.
func (o *zObjectType) Extend(fields ...zField) *zObjectType {
	c := *o
	c.fields = append([]zField(nil), o.fields...)
	c.refine = nil
	for _, field := range fields {
		replaced := false
		for index := range c.fields {
			if c.fields[index].name == field.name {
				c.fields[index] = field
				replaced = true
			}
		}
		if !replaced {
			c.fields = append(c.fields, field)
		}
	}
	return &c
}

// Omit is `.omit({...})`.
func (o *zObjectType) Omit(names ...string) *zObjectType {
	c := *o
	c.fields = nil
	c.refine = nil
	for _, field := range o.fields {
		omitted := false
		for _, name := range names {
			omitted = omitted || name == field.name
		}
		if !omitted {
			c.fields = append(c.fields, field)
		}
	}
	return &c
}

// Partial is `.partial()`.
func (o *zObjectType) Partial() *zObjectType {
	c := *o
	c.fields = make([]zField, len(o.fields))
	c.refine = nil
	for index, field := range o.fields {
		c.fields[index] = zField{name: field.name, t: zOptional(unwrapDefault(field.t))}
	}
	return &c
}

func unwrapDefault(t zType) zType {
	if d, ok := t.(zDefaultType); ok {
		return d.inner
	}
	return t
}

// Refine is `.refine(check, {message})`.
func (o *zObjectType) Refine(check func(*sf.Object) bool, message string) *zObjectType {
	c := *o
	c.refine = append(append([]zRefinement(nil), o.refine...), zRefinement{check: check, message: message})
	return &c
}

func (o *zObjectType) field(name string) zType {
	for _, field := range o.fields {
		if field.name == name {
			return field.t
		}
	}
	return nil
}

func (o *zObjectType) parse(value any, path []any) (any, *zIssue) {
	object, ok := value.(*sf.Object)
	if !ok || object == nil {
		return nil, expected("object", value, path)
	}
	out := sf.NewObject()
	for _, field := range o.fields {
		member, present := object.Get(field.name)
		if !present || sf.IsUndefined(member) {
			member = zAbsent
		}
		parsed, issue := field.t.parse(member, with(path, field.name))
		if issue != nil {
			return nil, issue
		}
		if parsed != zAbsent {
			out.Set(field.name, parsed)
		}
	}
	if o.strict {
		for _, key := range object.Keys() {
			if o.field(key) == nil {
				return nil, &zIssue{Path: path, Message: fmt.Sprintf("Unrecognized key: %q", key)}
			}
		}
	}
	for _, refinement := range o.refine {
		if !refinement.check(out) {
			return nil, &zIssue{Path: path, Message: refinement.message}
		}
	}
	return out, nil
}

type zArrayType struct {
	item     zType
	min, max int
}

func zArray(item zType) *zArrayType { return &zArrayType{item: item, min: -1, max: -1} }

func (a *zArrayType) Min(n int) *zArrayType { c := *a; c.min = n; return &c }
func (a *zArrayType) Max(n int) *zArrayType { c := *a; c.max = n; return &c }

func (a *zArrayType) parse(value any, path []any) (any, *zIssue) {
	items, ok := value.([]any)
	if !ok {
		return nil, expected("array", value, path)
	}
	out := make([]any, len(items))
	for index, item := range items {
		parsed, issue := a.item.parse(item, with(path, index))
		if issue != nil {
			return nil, issue
		}
		out[index] = parsed
	}
	if a.min >= 0 && len(items) < a.min {
		return nil, &zIssue{Path: path, Message: fmt.Sprintf("Too small: expected array to have >=%d items", a.min)}
	}
	if a.max >= 0 && len(items) > a.max {
		return nil, &zIssue{Path: path, Message: fmt.Sprintf("Too big: expected array to have <=%d items", a.max)}
	}
	return out, nil
}

type zTupleType struct {
	items  []zType
	refine func([]any) bool
}

func zTuple(items ...zType) *zTupleType { return &zTupleType{items: items} }

func (t *zTupleType) Refine(check func([]any) bool) *zTupleType {
	c := *t
	c.refine = check
	return &c
}

func (t *zTupleType) parse(value any, path []any) (any, *zIssue) {
	items, ok := value.([]any)
	if !ok {
		return nil, expected("tuple", value, path)
	}
	if len(items) != len(t.items) {
		return nil, &zIssue{Path: path, Message: fmt.Sprintf("Invalid input: expected tuple of %d items", len(t.items))}
	}
	out := make([]any, len(items))
	for index, item := range items {
		parsed, issue := t.items[index].parse(item, with(path, index))
		if issue != nil {
			return nil, issue
		}
		out[index] = parsed
	}
	if t.refine != nil && !t.refine(out) {
		return nil, &zIssue{Path: path, Message: "Invalid input"}
	}
	return out, nil
}

type zUnionType struct{ options []zType }

func zUnion(options ...zType) zType { return zUnionType{options: options} }

func (u zUnionType) parse(value any, path []any) (any, *zIssue) {
	for _, option := range u.options {
		if parsed, issue := option.parse(value, path); issue == nil {
			return parsed, nil
		}
	}
	return nil, &zIssue{Path: path, Message: "Invalid input"}
}

type zDiscriminatedType struct {
	key     string
	options []*zObjectType
}

func zDiscriminated(key string, options ...*zObjectType) *zDiscriminatedType {
	return &zDiscriminatedType{key: key, options: options}
}

func (d *zDiscriminatedType) parse(value any, path []any) (any, *zIssue) {
	object, ok := value.(*sf.Object)
	if !ok || object == nil {
		return nil, expected("object", value, path)
	}
	tag, _ := object.Get(d.key)
	for _, option := range d.options {
		if literal, ok := option.field(d.key).(zLiteralType); ok && literal.value == tag {
			return option.parse(value, path)
		}
	}
	return nil, &zIssue{Path: with(path, d.key), Message: "Invalid input"}
}

type zJSONType struct{}

// zJSON is `z.json()`: any JSON value.
func zJSON() zType { return zJSONType{} }

func (zJSONType) parse(value any, path []any) (any, *zIssue) {
	if value == zAbsent || !sf.IsJSONValue(value) {
		return nil, expected("JSON", value, path)
	}
	return value, nil
}

type zRecordType struct{ value zType }

// zRecord is `z.record(z.string(), value)`.
func zRecord(value zType) zType { return zRecordType{value: value} }

func (r zRecordType) parse(value any, path []any) (any, *zIssue) {
	object, ok := value.(*sf.Object)
	if !ok || object == nil {
		return nil, expected("record", value, path)
	}
	out := sf.NewObject()
	var issue *zIssue
	object.Range(func(key string, member sf.Value) bool {
		var parsed any
		parsed, issue = r.value.parse(member, with(path, key))
		if issue != nil {
			return false
		}
		out.Set(key, parsed)
		return true
	})
	if issue != nil {
		return nil, issue
	}
	return out, nil
}

// zParse runs schema.parse on a JSON-compatible Go value or ordered value.
func zParse(schema zType, value any) (any, error) {
	input, err := asJSONValue(value)
	if err != nil {
		return nil, err
	}
	parsed, issue := schema.parse(input, nil)
	if issue != nil {
		return nil, issue
	}
	return parsed, nil
}

// zDecode runs schema.parse and decodes its output into T.
func zDecode[T any](schema zType, value any) (T, error) {
	var out T
	parsed, err := zParse(schema, value)
	if err != nil {
		return out, err
	}
	raw, err := sf.MarshalJS(parsed)
	if err != nil {
		return out, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	err = decoder.Decode(&out)
	return out, err
}

func asJSONValue(value any) (any, error) {
	switch value.(type) {
	case *zAbsentType:
		return value, nil
	case nil, string, bool, float64, *sf.Object, []any:
		if sf.IsJSONValue(value) {
			return value, nil
		}
	}
	return toJSONValue(value)
}
