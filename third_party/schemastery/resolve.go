// Schema.resolve and the built-in type resolvers of DSH
// vendor/schemastery/src/index.ts, with ValidationError.

package schemastery

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// Options are the runtime validation options (Schemastery.Options).
type Options struct {
	// Autofix removes invalid object properties instead of failing, falling
	// back to the property's default.
	Autofix bool
	// Ignore skips validation for selected values and schema nodes.
	Ignore func(data any, schema *Schema) bool
	// Path is the location used to prefix nested errors: string keys and int
	// indexes.
	Path []any

	checkedVolatile bool
}

func (o *Options) child(key any) *Options {
	out := *o
	out.Path = append(append([]any(nil), o.Path...), key)
	return &out
}

// ValidationError is a Schemastery validation failure. Its message carries
// the `$.path[0]` prefix of the failing location.
type ValidationError struct {
	// Message is the full message including the path prefix.
	Message string
	// Path is the failing location.
	Path []any
	// Detail is the message without the path prefix (Cordis keeps the two
	// apart: `{ message, path }`).
	Detail string
}

func (e *ValidationError) Error() string { return e.Message }

// FieldIssues lists the rejected values as (message, path) pairs, pair by pair,
// so a consumer in another package can rebuild Cordis's `{ message, path }`
// issues without sharing a type. The message has no `$.path` prefix (Cordis
// keeps the two apart). Schemastery reports the first rejection, so both slices
// hold one element.
func (e *ValidationError) FieldIssues() ([]string, [][]any) {
	if e == nil {
		return nil, nil
	}
	return []string{e.Detail}, [][]any{append([]any(nil), e.Path...)}
}

// NewValidationError builds a ValidationError for options' path
// (`new ValidationError(message, options)`).
func NewValidationError(message string, options *Options) *ValidationError {
	var path []any
	if options != nil {
		path = append(path, options.Path...)
	}
	prefix := "$"
	for _, segment := range path {
		switch v := segment.(type) {
		case string:
			prefix += "." + v
		case int:
			prefix += "[" + strconv.Itoa(v) + "]"
		default:
			if n, ok := cosmokit.ToNumber(v); ok {
				prefix += "[" + cosmokit.NumberToString(n) + "]"
			}
		}
	}
	detail := message
	if prefix != "$" {
		message = prefix + " " + message
	}
	return &ValidationError{Message: message, Path: path, Detail: detail}
}

// IsValidationError reports whether err is (or wraps) a ValidationError.
func IsValidationError(err error) bool {
	var target *ValidationError
	return errors.As(err, &target)
}

var (
	resolversMu sync.RWMutex
	resolvers   = map[string]Resolver{}
)

// Extend registers the resolver of a custom schema type (Schema.extend).
func Extend(typ string, resolve Resolver) {
	resolversMu.Lock()
	defer resolversMu.Unlock()
	resolvers[typ] = resolve
}

func resolverFor(typ string) Resolver {
	resolversMu.RLock()
	defer resolversMu.RUnlock()
	return resolvers[typ]
}

func validateVolatileSchema(schema *Schema, path []any, blocked bool, seen map[*Schema]map[bool]bool) error {
	states := seen[schema]
	if states == nil {
		states = map[bool]bool{}
		seen[schema] = states
	}
	if states[blocked] {
		return nil
	}
	states[blocked] = true
	if schema.meta.Volatile() && blocked {
		return NewValidationError("volatile fields require a fixed object path without an enclosing volatile field", &Options{Path: path})
	}
	nested := blocked || schema.meta.Volatile()
	extend := func(key any) []any { return append(append([]any(nil), path...), key) }
	if schema.Dict != nil {
		for _, key := range schema.DictKeys {
			if err := validateVolatileSchema(schema.Dict[key], extend(key), nested, seen); err != nil {
				return err
			}
		}
	}
	if schema.SKey != nil {
		if err := validateVolatileSchema(schema.SKey, extend("<key>"), true, seen); err != nil {
			return err
		}
	}
	if schema.Inner != nil {
		if err := validateVolatileSchema(schema.Inner, extend("*"), true, seen); err != nil {
			return err
		}
	}
	for index, item := range schema.List {
		if err := validateVolatileSchema(item, extend(strconv.Itoa(index)), true, seen); err != nil {
			return err
		}
	}
	return nil
}

// Resolve validates data against schema and returns `[output, adapted?]`
// (Schema.resolve). It may rewrite data in place: adapted values, renamed
// dictionary keys and, with Autofix, removed properties.
func Resolve(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	if schema == nil {
		return value(data), nil
	}
	if options == nil {
		options = &Options{}
	}
	if !options.checkedVolatile {
		if err := validateVolatileSchema(schema, options.Path, false, map[*Schema]map[bool]bool{}); err != nil {
			return Result{}, err
		}
		copied := *options
		copied.checkedVolatile = true
		options = &copied
	}
	if schema.meta.Volatile() {
		inner := schema.copy()
		inner.meta = schema.meta.with("volatile", false)
		result, err := Resolve(data, inner, options, strict)
		if err != nil {
			return Result{}, err
		}
		ref, err := cosmokit.CreateVolatile(result.Value)
		if err != nil {
			return Result{}, NewValidationError(err.Error(), options)
		}
		result.Value = ref
		return result, nil
	}
	if options.Ignore != nil && options.Ignore(data, schema) {
		return value(data), nil
	}
	if cosmokit.IsNullable(data) && schema.Type != "lazy" {
		if schema.meta.Required() {
			return Result{}, NewValidationError("missing required value", options)
		}
		current := schema
		fallback := schema.meta.Default()
		for current != nil && current.Type == "intersect" && cosmokit.IsNullable(fallback) {
			if len(current.List) == 0 {
				current = nil
				break
			}
			current = current.List[0]
			fallback = current.meta.Default()
		}
		if cosmokit.IsNullable(fallback) {
			return value(data), nil
		}
		data = cosmokit.Clone(fallback)
	}
	callback := resolverFor(schema.Type)
	if callback == nil {
		return Result{}, NewValidationError(fmt.Sprintf("unsupported type %q", schema.Type), options)
	}
	result, err := callback(data, schema, options, strict)
	if err != nil {
		if !schema.meta.Loose() {
			return Result{}, err
		}
		return value(schema.meta.Default()), nil
	}
	return result, nil
}

// Parse validates data (`schema(data, options)`): the output value. data may
// be rewritten in place (see Resolve).
func (s *Schema) Parse(data any, options ...Options) (any, error) {
	opts := &Options{}
	if len(options) > 0 {
		opts = &options[0]
	}
	result, err := Resolve(data, s, opts, false)
	return result.Value, err
}

func init() {
	Extend("lazy", func(data any, schema *Schema, options *Options, strict bool) (Result, error) {
		inner, err := schema.lazyInner(options.Path, true)
		if err != nil {
			return Result{}, err
		}
		return Resolve(data, inner, options, strict)
	})
	Extend("any", func(data any, _ *Schema, _ *Options, _ bool) (Result, error) { return value(data), nil })
	Extend("never", func(data any, _ *Schema, options *Options, _ bool) (Result, error) {
		return Result{}, NewValidationError("expected nullable but got "+jsString(data), options)
	})
	Extend("const", func(data any, schema *Schema, options *Options, _ bool) (Result, error) {
		if cosmokit.DeepEqual(data, schema.Value, false) {
			return value(schema.Value), nil
		}
		return Result{}, NewValidationError(fmt.Sprintf("expected %s but got %s", jsString(schema.Value), jsString(data)), options)
	})
	Extend("string", resolveString)
	Extend("number", resolveNumber)
	Extend("boolean", func(data any, _ *Schema, options *Options, _ bool) (Result, error) {
		if b, ok := data.(bool); ok {
			return value(b), nil
		}
		return Result{}, NewValidationError("expected boolean but got "+jsString(data), options)
	})
	Extend("bitset", resolveBitset)
	Extend("function", func(data any, _ *Schema, options *Options, _ bool) (Result, error) {
		if isFunc(data) {
			return value(data), nil
		}
		return Result{}, NewValidationError("expected function but got "+jsString(data), options)
	})
	Extend("is", func(data any, schema *Schema, options *Options, _ bool) (Result, error) {
		if !cosmokit.IsNullable(data) {
			if schema.Instance != nil && schema.Instance(data) || schema.Instance == nil && typeName(data) == schema.Constructor {
				return value(data), nil
			}
		}
		return Result{}, NewValidationError(fmt.Sprintf("expected %s but got %s", schema.Constructor, jsString(data)), options)
	})
	Extend("array", resolveArray)
	Extend("dict", resolveDict)
	Extend("tuple", resolveTuple)
	Extend("object", resolveObject)
	Extend("union", resolveUnion)
	Extend("intersect", resolveIntersect)
	Extend("transform", resolveTransform)
}

func checkWithinRange(data float64, meta *Meta, description string, options *Options, skipMin bool) error {
	max, ok := meta.Max()
	if !ok {
		max = math.Inf(1)
	}
	min, ok := meta.Min()
	if !ok {
		min = math.Inf(-1)
	}
	if data > max {
		return NewValidationError(fmt.Sprintf("expected %s <= %s but got %s", description, cosmokit.NumberToString(max), cosmokit.NumberToString(data)), options)
	}
	if data < min && !skipMin {
		return NewValidationError(fmt.Sprintf("expected %s >= %s but got %s", description, cosmokit.NumberToString(min), cosmokit.NumberToString(data)), options)
	}
	return nil
}

func resolveString(data any, schema *Schema, options *Options, _ bool) (Result, error) {
	text, ok := data.(string)
	if !ok {
		return Result{}, NewValidationError("expected string but got "+jsString(data), options)
	}
	if pattern := schema.meta.Pattern(); pattern != nil {
		compiled, err := compileJSRegExp(pattern.Source, pattern.Flags)
		if err != nil {
			return Result{}, NewValidationError(err.Error(), options)
		}
		if !compiled.MatchString(text) {
			return Result{}, NewValidationError(fmt.Sprintf("expect string to match regexp /%s/%s", pattern.Source, pattern.Flags), options)
		}
	}
	if err := checkWithinRange(float64(len(utf16.Encode([]rune(text)))), schema.meta, "string length", options, false); err != nil {
		return Result{}, err
	}
	return value(text), nil
}

var regexpCache sync.Map

// compileJSRegExp compiles a JavaScript RegExp source with its flags into a
// Go (RE2) regexp: `i`, `m` and `s` map to inline flags; `g`, `y`, `u`, `d`
// and `v` do not affect a single test.
func compileJSRegExp(source, flags string) (*regexp.Regexp, error) {
	key := flags + "/" + source
	if cached, ok := regexpCache.Load(key); ok {
		return cached.(*regexp.Regexp), nil
	}
	inline := ""
	for _, flag := range flags {
		switch flag {
		case 'i', 'm', 's':
			inline += string(flag)
		case 'g', 'y', 'u', 'd', 'v':
		default:
			return nil, fmt.Errorf("Invalid flags supplied to RegExp constructor '%s'", flags)
		}
	}
	expr := source
	if inline != "" {
		expr = "(?" + inline + ")" + source
	}
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("Invalid regular expression: /%s/%s: %v", source, flags, err)
	}
	regexpCache.Store(key, compiled)
	return compiled, nil
}

// decimalShift and isMultipleOf follow DSH's string-based decimal arithmetic.
func decimalShift(data float64, digits int) float64 {
	text := cosmokit.NumberToString(data)
	if strings.Contains(text, "e") {
		return data * math.Pow(10, float64(digits))
	}
	index := strings.Index(text, ".")
	if index == -1 {
		return data * math.Pow(10, float64(digits))
	}
	frac := text[index+1:]
	integer := text[:index]
	if len(frac) <= digits {
		parsed, _ := strconv.ParseFloat(integer+frac+strings.Repeat("0", digits-len(frac)), 64)
		return parsed
	}
	parsed, _ := strconv.ParseFloat(integer+frac[:digits]+"."+frac[digits:], 64)
	return parsed
}

var decimalPattern = regexp.MustCompile(`^\d+\.\d+$`)

func isMultipleOf(data, min, step float64) bool {
	step = math.Abs(step)
	stepText := cosmokit.NumberToString(step)
	if !decimalPattern.MatchString(stepText) {
		return math.Mod(data-min, step) == 0
	}
	digits := len(stepText) - strings.Index(stepText, ".") - 1
	return math.Mod(math.Abs(decimalShift(data, digits)-decimalShift(min, digits)), decimalShift(step, digits)) == 0
}

func resolveNumber(data any, schema *Schema, options *Options, _ bool) (Result, error) {
	number, ok := cosmokit.ToNumber(data)
	if !ok {
		return Result{}, NewValidationError("expected number but got "+jsString(data), options)
	}
	if err := checkWithinRange(number, schema.meta, "number", options, false); err != nil {
		return Result{}, err
	}
	if step, ok := schema.meta.Step(); ok && step != 0 && !math.IsNaN(step) {
		min, ok := schema.meta.Min()
		if !ok {
			min = 0
		}
		if !isMultipleOf(number, min, step) {
			return Result{}, NewValidationError(fmt.Sprintf("expected number multiple of %s but got %s", cosmokit.NumberToString(step), cosmokit.NumberToString(number)), options)
		}
	}
	return value(number), nil
}

func resolveBitset(data any, schema *Schema, options *Options, _ bool) (Result, error) {
	var total int64
	var keys []any
	if number, ok := cosmokit.ToNumber(data); ok {
		total = int64(number)
		keys = []any{}
		for _, bit := range schema.Bits {
			if total&bit.Value != 0 {
				keys = append(keys, bit.Key)
			}
		}
	} else if list, ok := data.([]any); ok {
		keys = list
		for _, item := range list {
			key, ok := item.(string)
			if !ok {
				return Result{}, NewValidationError("expected string but got "+jsString(item), options)
			}
			for _, bit := range schema.Bits {
				if bit.Key == key {
					total |= bit.Value
				}
			}
		}
	} else {
		return Result{}, NewValidationError("expected number or array but got "+jsString(data), options)
	}
	if def, ok := cosmokit.ToNumber(schema.meta.Default()); ok && float64(total) == def {
		return value(float64(total)), nil
	}
	return Result{Value: float64(total), Adapted: keys, HasAdapted: true}, nil
}

// container is a parent value property() reads from and writes back into.
type container interface {
	get(key any) (any, bool)
	set(key any, value any)
	remove(key any)
}

// plainObject reads an object value: a plain map, or an ordered config object
// (`session-format`), which the schema walk reads through a detached map. The
// ordered value itself is never mutated; a host that needs its member order
// restores it afterwards.
func plainObject(value any) (map[string]any, bool) {
	switch x := value.(type) {
	case map[string]any:
		return x, x != nil
	case *sf.Object:
		if x == nil {
			return nil, false
		}
		out := make(map[string]any, x.Len())
		x.Range(func(key string, item sf.Value) bool {
			out[key] = item
			return true
		})
		return out, true
	}
	return nil, false
}

type objectContainer map[string]any

func (o objectContainer) get(key any) (any, bool) { v, ok := o[key.(string)]; return v, ok }
func (o objectContainer) set(key any, v any)      { o[key.(string)] = v }
func (o objectContainer) remove(key any)          { delete(o, key.(string)) }

type arrayContainer []any

func (a arrayContainer) get(key any) (any, bool) {
	i := key.(int)
	if i < len(a) {
		return a[i], true
	}
	return nil, false
}
func (a arrayContainer) set(key any, v any) {
	if i := key.(int); i < len(a) {
		a[i] = v
	}
}
func (a arrayContainer) remove(key any) { a.set(key, nil) }

func property(data container, key any, schema *Schema, options *Options) (any, error) {
	item, _ := data.get(key)
	result, err := Resolve(item, schema, options.child(key), false)
	if err != nil {
		if !options.Autofix {
			return nil, err
		}
		data.remove(key)
		if schema.meta.Volatile() {
			ref, _ := cosmokit.CreateVolatile(schema.meta.Default())
			return ref, nil
		}
		return schema.meta.Default(), nil
	}
	if result.HasAdapted {
		data.set(key, result.Adapted)
	}
	return result.Value, nil
}

func resolveArray(data any, schema *Schema, options *Options, _ bool) (Result, error) {
	list, ok := data.([]any)
	if !ok {
		return Result{}, NewValidationError("expected array but got "+jsString(data), options)
	}
	if err := checkWithinRange(float64(len(list)), schema.meta, "array length", options, schema.Inner.meta.HasDefault()); err != nil {
		return Result{}, err
	}
	out := make([]any, len(list))
	for i := range list {
		item, err := property(arrayContainer(list), i, schema.Inner, options)
		if err != nil {
			return Result{}, err
		}
		out[i] = item
	}
	return value(out), nil
}

func resolveDict(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	object, ok := plainObject(data)
	if !ok || object == nil {
		return Result{}, NewValidationError("expected object but got "+jsString(data), options)
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := map[string]any{}
	for _, key := range keys {
		resolved, err := Resolve(key, schema.SKey, options, false)
		if err != nil {
			if strict {
				continue
			}
			return Result{}, err
		}
		rKey := jsString(resolved.Value)
		item, err := property(objectContainer(object), key, schema.Inner, options)
		if err != nil {
			return Result{}, err
		}
		result[rKey] = item
		if current, ok := object[key]; ok {
			object[rKey] = current
		} else {
			delete(object, rKey)
		}
		if key != rKey {
			delete(object, key)
		}
	}
	return value(result), nil
}

func resolveTuple(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	list, ok := data.([]any)
	if !ok {
		return Result{}, NewValidationError("expected array but got "+jsString(data), options)
	}
	result := make([]any, 0, len(schema.List))
	for i, inner := range schema.List {
		item, err := property(arrayContainer(list), i, inner, options)
		if err != nil {
			return Result{}, err
		}
		result = append(result, item)
	}
	if strict {
		return value(result), nil
	}
	if len(list) > len(schema.List) {
		result = append(result, list[len(schema.List):]...)
	}
	return value(result), nil
}

func merge(result, data map[string]any) {
	for key, item := range data {
		if _, ok := result[key]; ok {
			continue
		}
		result[key] = item
	}
}

func resolveObject(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	object, ok := plainObject(data)
	if !ok || object == nil {
		return Result{}, NewValidationError("expected object but got "+jsString(data), options)
	}
	result := map[string]any{}
	for _, key := range schema.DictKeys {
		item, err := property(objectContainer(object), key, schema.Dict[key], options)
		if err != nil {
			return Result{}, err
		}
		_, present := object[key]
		if !cosmokit.IsNullable(item) || present {
			result[key] = item
		}
	}
	if !strict {
		merge(result, object)
	}
	return value(result), nil
}

func resolveUnion(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	for _, inner := range schema.List {
		result, err := Resolve(data, inner, options, strict)
		if err == nil {
			return result, nil
		}
	}
	return Result{}, NewValidationError(fmt.Sprintf("expected %s but got %s", schema.String(), jsonStringify(data)), options)
}

func resolveIntersect(data any, schema *Schema, options *Options, strict bool) (Result, error) {
	if len(schema.List) == 0 {
		return value(data), nil
	}
	var result any
	fail := func() (Result, error) {
		return Result{}, NewValidationError(fmt.Sprintf("expected %s but got %s", schema.String(), jsonStringify(data)), options)
	}
	for _, inner := range schema.List {
		resolved, err := Resolve(data, inner, options, true)
		if err != nil {
			return Result{}, err
		}
		item := resolved.Value
		if cosmokit.IsNullable(item) {
			continue
		}
		if cosmokit.IsNullable(result) {
			result = item
		} else if jsTypeof(result) != jsTypeof(item) {
			return fail()
		} else if jsTypeof(item) == "object" {
			target, ok1 := result.(map[string]any)
			source, ok2 := item.(map[string]any)
			if ok1 && ok2 {
				merge(target, source)
			}
		} else if !jsStrictEqual(result, item) {
			return fail()
		}
	}
	if object, ok := data.(map[string]any); ok && !strict && object != nil {
		if target, ok := result.(map[string]any); ok {
			merge(target, object)
		}
	}
	return value(result), nil
}

func resolveTransform(data any, schema *Schema, options *Options, _ bool) (Result, error) {
	resolved, err := Resolve(data, schema.Inner, options, true)
	if err != nil {
		return Result{}, err
	}
	adapted := data
	if resolved.HasAdapted {
		adapted = resolved.Adapted
	}
	if schema.Callback == nil {
		return Result{}, NewValidationError("transform callback is not a function", options)
	}
	converted, err := schema.Callback(resolved.Value, options)
	if err != nil {
		return Result{}, err
	}
	if schema.Preserve {
		return value(converted), nil
	}
	convertedAdapted, err := schema.Callback(adapted, options)
	if err != nil {
		return Result{}, err
	}
	return Result{Value: converted, Adapted: convertedAdapted, HasAdapted: true}, nil
}
