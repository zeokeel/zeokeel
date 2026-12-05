// Port of DSH vendor/schemastery/src/index.ts: the Schema node, its static
// constructors and instance builder methods.

package schemastery

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// uidCounter is `globalThis.__schemastery_index__`: every node creation,
// including each builder-method copy, takes the next uid.
var uidCounter atomic.Int64

// TransformFunc converts the value a transform's inner schema validated. A
// returned *ValidationError (see NewValidationError) is reported verbatim.
type TransformFunc func(value any, options *Options) (any, error)

// Resolver validates data against one node type (DSH Schemastery.Resolve):
// it returns the output value and, when the input must be rewritten in place,
// the adapted input.
type Resolver func(data any, schema *Schema, options *Options, strict bool) (Result, error)

// Result is `[output, adapted?]`.
type Result struct {
	Value any
	// Adapted is written back into the parent container when HasAdapted.
	Adapted    any
	HasAdapted bool
}

func value(v any) Result { return Result{Value: v} }

// Bit is one named bit of a Bitset schema.
type Bit struct {
	Key   string
	Value int64
}

// Prop is one ordered property of an Object schema.
type Prop struct {
	Key    string
	Schema *Schema
}

// Field declares one Object property; schema is a *Schema or any value
// From accepts.
func Field(key string, schema any) Prop { return Prop{Key: key, Schema: From(schema)} }

// Schema is one Schemastery node.
type Schema struct {
	uid  int64
	Type string
	meta *Meta

	Inner *Schema
	SKey  *Schema
	List  []*Schema
	// Dict holds Object properties; DictKeys is their declaration order.
	Dict     map[string]*Schema
	DictKeys []string
	Bits     []Bit
	// Value is a Const schema's constant.
	Value any
	// Callback is a Transform schema's converter; CallbackSource is the
	// JavaScript source DSH serialises in its place (`callback.toString()`).
	Callback       TransformFunc
	CallbackSource string
	// Preserve is a Transform schema's `preserve` flag (HasPreserve: passed).
	Preserve    bool
	HasPreserve bool
	// Constructor names an Is schema's class; Instance tests membership.
	Constructor string
	Instance    func(value any) bool
	// Builder constructs a Lazy schema's inner node on first use.
	Builder func() *Schema
	// Refine (Go-only, never serialised) is an extra check Validate runs on
	// the resolved value; see WithRefine.
	Refine func(value any) error

	// fields is the own-property order toJSON() emits after "type".
	fields []string
	lazyMu *sync.Mutex
}

// UID is the node's process-unique id (DSH `schema.uid`).
func (s *Schema) UID() int64 { return s.uid }

// Meta is the node metadata.
func (s *Schema) Meta() *Meta { return s.meta }

func newSchema(typ string, fields ...string) *Schema {
	return &Schema{uid: uidCounter.Add(1) - 1, Type: typ, meta: newMeta(), fields: fields, lazyMu: &sync.Mutex{}}
}

// copy is `Schema(this)`: a new node (new uid) sharing children and meta
// until a builder replaces them.
func (s *Schema) copy() *Schema {
	out := *s
	out.uid = uidCounter.Add(1) - 1
	return &out
}

func (s *Schema) withMeta(key string, value any) *Schema {
	out := s.copy()
	out.meta = s.meta.with(key, value)
	return out
}

func boolArg(values []bool) bool {
	if len(values) == 0 {
		return true
	}
	return values[0]
}

// Required marks nullable input invalid unless a default supplies a
// fallback; Required(false) clears it.
func (s *Schema) Required(value ...bool) *Schema { return s.withMeta("required", boolArg(value)) }

// Disabled marks the node disabled for form UIs.
func (s *Schema) Disabled(value ...bool) *Schema { return s.withMeta("disabled", boolArg(value)) }

// Collapse requests collapsed rendering.
func (s *Schema) Collapse(value ...bool) *Schema { return s.withMeta("collapse", boolArg(value)) }

// Hidden hides the node from UI renderers.
func (s *Schema) Hidden(value ...bool) *Schema { return s.withMeta("hidden", boolArg(value)) }

// Loose returns the default instead of failing when validation fails.
func (s *Schema) Loose(value ...bool) *Schema { return s.withMeta("loose", boolArg(value)) }

// Default sets the fallback value used for nullable input.
func (s *Schema) Default(value any) *Schema { return s.withMeta("default", value) }

// DefaultUndefined is DSH `.default(undefined)`: the key never reaches the
// serialized schema (JSON.stringify drops undefined), and validation behaves
// as if no fallback were declared. Distinct from Default(nil), which is DSH
// `.default(null)` and must serialize `"default":null`.
func (s *Schema) DefaultUndefined() *Schema { return s.withMeta("default", undefined) }

// Link attaches an external documentation link.
func (s *Schema) Link(link string) *Schema { return s.withMeta("link", link) }

// Comment attaches an auxiliary comment.
func (s *Schema) Comment(text string) *Schema { return s.withMeta("comment", text) }

// Description attaches a plain description.
func (s *Schema) Description(text string) *Schema { return s.withMeta("description", text) }

// Max sets an inclusive maximum for numbers or collection lengths.
func (s *Schema) Max(value float64) *Schema { return s.withMeta("max", value) }

// Min sets an inclusive minimum for numbers or collection lengths.
func (s *Schema) Min(value float64) *Schema { return s.withMeta("min", value) }

// Step sets the numeric increment constraint.
func (s *Schema) Step(value float64) *Schema { return s.withMeta("step", value) }

// Role attaches a renderer role and optional role-specific metadata.
func (s *Schema) Role(role string, extra ...any) *Schema {
	out := s.copy()
	out.meta = s.meta.with("role", role)
	if len(extra) > 0 {
		out.meta.set("extra", extra[0])
	} else {
		out.meta.set("extra", undefined)
	}
	return out
}

// Extra attaches arbitrary metadata under key.
func (s *Schema) Extra(key string, value any) *Schema { return s.withMeta(key, value) }

func (s *Schema) badge(text, kind string) *Schema {
	out := s.copy()
	out.meta = s.meta.clone()
	out.meta.set("badges", append(append([]Badge(nil), out.meta.Badges()...), Badge{Text: text, Type: kind}))
	return out
}

// Deprecated adds a `deprecated` danger badge.
func (s *Schema) Deprecated() *Schema { return s.badge("deprecated", "danger") }

// Experimental adds an `experimental` warning badge.
func (s *Schema) Experimental() *Schema { return s.badge("experimental", "warning") }

// Pattern requires strings to match a JavaScript regular expression given as
// its source and flags.
func (s *Schema) Pattern(source string, flags ...string) *Schema {
	pattern := &Pattern{Source: source}
	if len(flags) > 0 {
		pattern.Flags = flags[0]
	}
	return s.withMeta("pattern", pattern)
}

// Volatile parses this config field as a stable *cosmokit.Volatile reference
// containing immutable data. It panics when the node is already volatile
// (DSH TypeError).
func (s *Schema) Volatile() *Schema {
	if s.meta.Volatile() {
		panic(fmt.Errorf("volatile schema is already wrapped"))
	}
	return s.Extra("volatile", true)
}

// CallbackSource sets the JavaScript source a Transform schema serialises as
// its `callback` (DSH emits `callback.toString()`).
func (s *Schema) WithCallbackSource(source string) *Schema {
	out := s.copy()
	out.CallbackSource = source
	return out
}

// Set adds or replaces an Object property in place.
func (s *Schema) Set(key string, schema *Schema) *Schema {
	if _, ok := s.Dict[key]; !ok {
		s.DictKeys = append(s.DictKeys, key)
	}
	if s.Dict == nil {
		s.Dict = map[string]*Schema{}
	}
	s.Dict[key] = schema
	return s
}

// Push appends a tuple, union or intersection member in place.
func (s *Schema) Push(schema *Schema) *Schema {
	s.List = append(s.List, schema)
	return s
}

// Constructor sentinels for From (DSH `String`, `Number`, `Boolean`,
// `Function` constructors).
type constructor int

const (
	StringType constructor = iota + 1
	NumberType
	BooleanType
	FunctionType
)

// From infers a schema: nil → Any; a string/number/bool → its Const, required;
// a *Schema → itself; a constructor sentinel → its required primitive.
func From(source any) *Schema {
	switch v := source.(type) {
	case nil:
		return Any()
	case *Schema:
		return v
	case string, bool:
		return Const(v).Required()
	case constructor:
		switch v {
		case StringType:
			return String().Required()
		case NumberType:
			return Number().Required()
		case BooleanType:
			return Boolean().Required()
		case FunctionType:
			return Function().Required()
		}
	}
	if _, ok := cosmokit.ToNumber(source); ok {
		return Const(source).Required()
	}
	panic(fmt.Errorf("cannot infer schema from %s", jsString(source)))
}

// Any accepts any value without validation.
func Any() *Schema { return newSchema("any", "meta") }

// Never accepts only nullable input.
func Never() *Schema { return newSchema("never", "meta") }

// Const accepts exactly one constant value.
func Const(v any) *Schema {
	s := newSchema("const", "meta", "value")
	s.Value = v
	return s
}

// String accepts strings.
func String() *Schema { return newSchema("string", "meta") }

// Number accepts numbers.
func Number() *Schema { return newSchema("number", "meta") }

// Boolean accepts booleans.
func Boolean() *Schema { return newSchema("boolean", "meta") }

// Function accepts Go func values.
func Function() *Schema { return newSchema("function", "meta") }

// Natural accepts non-negative integers.
func Natural() *Schema { return Number().Step(1).Min(0) }

// Percent accepts a number between 0 and 1 rendered as a slider.
func Percent() *Schema { return Number().Step(0.01).Min(0).Max(1).Role("slider") }

// Bitset accepts a numeric bitset or a list of bit names, normalised to a
// number.
func Bitset(bits ...Bit) *Schema {
	s := newSchema("bitset", "meta", "bits")
	s.Bits = append([]Bit{}, bits...)
	s.meta.set("default", 0.0)
	return s
}

// builtinInstances maps the JavaScript constructor names DSH tests with
// `Schema.is` to their Go representation.
var builtinInstances = map[string]func(any) bool{
	"Date":              func(v any) bool { _, ok := v.(time.Time); return ok },
	"RegExp":            func(v any) bool { r, ok := v.(*regexp.Regexp); return ok && r != nil },
	"ArrayBuffer":       func(v any) bool { _, ok := v.([]byte); return ok },
	"SharedArrayBuffer": func(any) bool { return false },
	"URL":               func(v any) bool { u, ok := v.(*url.URL); return ok && u != nil },
}

// Is accepts instances of a class named constructor. instance tests
// membership; nil uses the built-in mapping of Date (time.Time), RegExp
// (*regexp.Regexp), ArrayBuffer ([]byte) and URL (*url.URL), or else compares
// the Go type name with constructor.
func Is(constructor string, instance ...func(any) bool) *Schema {
	s := newSchema("is", "meta", "constructor")
	s.Constructor = constructor
	if len(instance) > 0 && instance[0] != nil {
		s.Instance = instance[0]
	} else if builtin, ok := builtinInstances[constructor]; ok {
		s.Instance = builtin
	}
	return s
}

// Array accepts arrays whose elements match inner.
func Array(inner any) *Schema {
	s := newSchema("array", "meta", "inner")
	s.Inner = From(inner)
	s.meta.set("default", []any{})
	return s
}

// Dict accepts objects whose values match inner and keys match sKey
// (default String()).
func Dict(inner any, sKey ...*Schema) *Schema {
	s := newSchema("dict", "meta", "inner", "sKey")
	s.Inner = From(inner)
	if len(sKey) > 0 && sKey[0] != nil {
		s.SKey = sKey[0]
	} else {
		s.SKey = String()
	}
	s.meta.set("default", map[string]any{})
	return s
}

// Tuple accepts arrays whose indexes match the listed schemas.
func Tuple(list ...any) *Schema {
	s := newSchema("tuple", "meta", "list")
	s.List = fromAll(list)
	s.meta.set("default", []any{})
	return s
}

// Object accepts objects with the declared properties.
func Object(props ...Prop) *Schema {
	s := newSchema("object", "meta", "dict")
	s.Dict = make(map[string]*Schema, len(props))
	for _, prop := range props {
		if _, dup := s.Dict[prop.Key]; !dup {
			s.DictKeys = append(s.DictKeys, prop.Key)
		}
		s.Dict[prop.Key] = prop.Schema
	}
	s.meta.set("default", map[string]any{})
	return s
}

// Union accepts values matching at least one member.
func Union(list ...any) *Schema {
	s := newSchema("union", "meta", "list")
	s.List = fromAll(list)
	return s
}

// Intersect accepts values matching every member, merging object outputs.
func Intersect(list ...any) *Schema {
	s := newSchema("intersect", "meta", "list")
	s.List = fromAll(list)
	return s
}

// Transform validates with inner, then converts the result with callback.
// With preserve the input is left untouched; otherwise the converted raw
// input is written back into the parent container.
func Transform(inner any, callback TransformFunc, preserve ...bool) *Schema {
	s := newSchema("transform", "meta", "inner", "callback", "preserve")
	s.Inner = From(inner)
	s.Callback = callback
	if len(preserve) > 0 {
		s.Preserve, s.HasPreserve = preserve[0], true
	}
	return s
}

// Lazy defers construction of a recursive schema until validation or
// serialisation.
func Lazy(builder func() *Schema) *Schema {
	s := newSchema("lazy", "inner", "meta")
	s.Builder = builder
	return s
}

func fromAll(list []any) []*Schema {
	out := make([]*Schema, len(list))
	for i, item := range list {
		out[i] = From(item)
	}
	return out
}

// lazyInner builds a lazy node's inner schema once.
func (s *Schema) lazyInner(path []any, check bool) (*Schema, error) {
	s.lazyMu.Lock()
	defer s.lazyMu.Unlock()
	if s.Inner == nil {
		// DSH assigns the built node itself and rewrites its meta in place.
		inner := s.Builder()
		merged := s.meta.clone()
		for _, key := range inner.meta.keys {
			merged.set(key, inner.meta.values[key])
		}
		inner.meta = merged
		s.Inner = inner
		if check {
			if err := validateVolatileSchema(inner, path, true, map[*Schema]map[bool]bool{}); err != nil {
				return nil, err
			}
		}
	}
	return s.Inner, nil
}

// Date accepts a time.Time or parses a datetime string into one.
func Date() *Schema {
	return Union(
		Is("Date"),
		Transform(String().Role("datetime"), func(v any, options *Options) (any, error) {
			text, _ := v.(string)
			for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
				if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
					return parsed, nil
				}
			}
			return nil, NewValidationError(fmt.Sprintf("invalid date %q", text), options)
		}, true).WithCallbackSource(dateCallbackSource),
	)
}

// RegExp accepts a *regexp.Regexp or compiles a string with flag.
func RegExp(flag ...string) *Schema {
	f := ""
	if len(flag) > 0 {
		f = flag[0]
	}
	return Union(
		Is("RegExp"),
		Transform(String().Role("regexp", map[string]any{"flag": f}), func(v any, options *Options) (any, error) {
			text, _ := v.(string)
			compiled, err := compileJSRegExp(text, f)
			if err != nil {
				return nil, NewValidationError(err.Error(), options)
			}
			return compiled, nil
		}, true).WithCallbackSource(regExpCallbackSource),
	)
}

// ArrayBuffer accepts bytes; with an encoding ("hex" or "base64") it also
// decodes strings.
func ArrayBuffer(encoding ...string) *Schema {
	list := []any{
		Is("ArrayBuffer"),
		Is("SharedArrayBuffer"),
		Transform(Any(), func(v any, options *Options) (any, error) {
			if b, ok := v.([]byte); ok {
				return append([]byte(nil), b...), nil
			}
			return nil, NewValidationError("expected ArrayBufferSource but got "+jsString(v), options)
		}, true).WithCallbackSource(arrayBufferSourceCallback),
	}
	if len(encoding) > 0 && encoding[0] != "" {
		enc := encoding[0]
		list = append(list, Transform(String(), func(v any, _ *Options) (any, error) {
			text, _ := v.(string)
			if enc == "base64" {
				return cosmokit.Binary.FromBase64(text), nil
			}
			return cosmokit.Binary.FromHex(text), nil
		}, true).WithCallbackSource(arrayBufferEncodingCallback))
	}
	return Union(list...)
}

// typeName is the Go name an Is schema compares when it has no Instance.
func typeName(v any) string {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return ""
	}
	return t.Name()
}

func mergeDesc(original any, messages map[string]any) map[string]any {
	result := map[string]any{}
	switch v := original.(type) {
	case string:
		result[""] = v
	case map[string]any:
		for key, item := range v {
			result[key] = item
		}
	}
	for locale, item := range messages {
		if object, ok := item.(map[string]any); ok {
			if desc, ok := object["$description"].(string); ok && desc != "" {
				result[locale] = desc
				continue
			}
			if desc, ok := object["$desc"].(string); ok && desc != "" {
				result[locale] = desc
				continue
			}
		}
		if text, ok := item.(string); ok {
			result[locale] = text
		}
	}
	return result
}

func getInner(item any) any {
	object, ok := item.(map[string]any)
	if !ok {
		return nil
	}
	if v, ok := object["$value"]; ok && v != nil {
		return v
	}
	return object["$inner"]
}

func extractKeys(item any) map[string]any {
	object, _ := item.(map[string]any)
	return cosmokit.FilterKeys(object, func(key string, _ any) bool { return len(key) == 0 || key[0] != '$' })
}

func member(item any, key string) any {
	if object, ok := item.(map[string]any); ok {
		return object[key]
	}
	return nil
}

// I18n returns a copy whose descriptions merge the locale messages
// (locale → text, or locale → nested message object with `$description` /
// `$desc`, per-key children, `$value`/`$inner` and `$key`).
func (s *Schema) I18n(messages map[string]any) *Schema {
	schema := s.copy()
	desc := mergeDesc(schema.meta.Description(), messages)
	if len(desc) > 0 {
		schema.meta = schema.meta.with("description", desc)
	}
	if schema.Dict != nil {
		dict := make(map[string]*Schema, len(schema.Dict))
		// Children are rebuilt in declaration order (JS object order), so
		// creation-ordered refs in toJSON() match DSH.
		for _, key := range schema.DictKeys {
			inner := schema.Dict[key]
			dict[key] = inner.I18n(cosmokit.MapValues(messages, func(data any, _ string) any {
				if inner := member(getInner(data), key); inner != nil {
					return inner
				}
				return member(data, key)
			}))
		}
		schema.Dict = dict
	}
	if schema.List != nil {
		list := make([]*Schema, len(schema.List))
		for index, inner := range schema.List {
			list[index] = inner.I18n(cosmokit.MapValues(messages, func(data any, _ string) any {
				if data == nil {
					data = map[string]any{}
				}
				if items, ok := getInner(data).([]any); ok {
					if index < len(items) {
						return items[index]
					}
					return nil
				}
				if items, ok := data.([]any); ok {
					if index < len(items) {
						return items[index]
					}
					return nil
				}
				return extractKeys(data)
			}))
		}
		schema.List = list
	}
	if schema.Inner != nil {
		schema.Inner = schema.Inner.I18n(cosmokit.MapValues(messages, func(data any, _ string) any {
			if inner := getInner(data); inner != nil {
				return inner
			}
			return extractKeys(data)
		}))
	}
	if schema.SKey != nil {
		schema.SKey = schema.SKey.I18n(cosmokit.MapValues(messages, func(data any, _ string) any {
			return member(data, "$key")
		}))
	}
	return schema
}

// Simplify removes values equal to schema defaults from a normalised value
// (nil = removed).
func (s *Schema) Simplify(v any) any {
	if ref, ok := v.(*cosmokit.Volatile); ok && ref != nil {
		v = ref.Get()
	}
	if cosmokit.DeepEqual(v, s.meta.Default(), s.Type == "dict") {
		return nil
	}
	if cosmokit.IsNullable(v) {
		return v
	}
	switch s.Type {
	case "object", "dict":
		object, ok := v.(map[string]any)
		if !ok {
			return v
		}
		result := map[string]any{}
		for key, item := range object {
			schema := s.Inner
			if s.Type == "object" {
				schema = s.Dict[key]
			}
			var simplified any
			if schema != nil {
				simplified = schema.Simplify(item)
			}
			if s.Type == "dict" || !cosmokit.IsNullable(simplified) {
				result[key] = simplified
			}
		}
		if cosmokit.DeepEqual(result, s.meta.Default(), s.Type == "dict") {
			return nil
		}
		return result
	case "array", "tuple":
		list, ok := v.([]any)
		if !ok {
			return v
		}
		result := make([]any, 0, len(list))
		for index, item := range list {
			schema := s.Inner
			if s.Type == "tuple" {
				schema = nil
				if index < len(s.List) {
					schema = s.List[index]
				}
			}
			if schema != nil {
				result = append(result, schema.Simplify(item))
			} else {
				result = append(result, item)
			}
		}
		return result
	case "intersect":
		result := map[string]any{}
		for _, item := range s.List {
			if object, ok := item.Simplify(v).(map[string]any); ok {
				for key, value := range object {
					result[key] = value
				}
			}
		}
		return result
	case "union":
		for _, schema := range s.List {
			if _, err := Resolve(cosmokit.Clone(v), schema, &Options{}, false); err == nil {
				return schema.Simplify(v)
			}
		}
	}
	return v
}
