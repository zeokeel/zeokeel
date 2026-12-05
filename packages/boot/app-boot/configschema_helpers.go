// JSON Schema combinators for the config-schema projector (DSH
// config-schema/projector.ts helpers: `constant`, `nullable`, `expressions`
// and `validateVolatilePlacement`).

package appboot

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// objectPrototypeNames is `Object.getOwnPropertyNames(Object.prototype)` in
// V8, in order; a native constant comparison also accepts these inherited
// members, so the projected pattern lists them.
var objectPrototypeNames = []string{
	"constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty",
	"__lookupGetter__", "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable",
	"toString", "valueOf", "__proto__", "toLocaleString",
}

var regexpSpecial = regexp.MustCompile(`[.*+?^${}()|\[\]\\]`)

// constantSchema projects one JSON constant, mirroring native constant
// equality (which treats omitted and null-valued object members alike).
func constantSchema(value sessionformat.Value, objectComparison func()) sessionformat.Value {
	switch typed := value.(type) {
	case []sessionformat.Value:
		prefix := make([]sessionformat.Value, len(typed))
		for index, item := range typed {
			prefix[index] = constantSchema(item, objectComparison)
		}
		schema := sessionformat.NewObject(
			"type", "array",
			"minItems", float64(len(typed)),
			"maxItems", float64(len(typed)),
			"items", false,
		)
		if len(prefix) > 0 {
			schema.Set("prefixItems", prefix)
		}
		return schema
	case *sessionformat.Object:
		objectComparison()
		properties := sessionformat.NewObject()
		required := []sessionformat.Value{}
		inherited := map[string]bool{}
		for _, name := range objectPrototypeNames {
			inherited[name] = true
		}
		for _, key := range typed.Keys() {
			child, _ := typed.Get(key)
			properties.Set(key, constantSchema(child, objectComparison))
			if !inherited[key] && child != nil {
				required = append(required, key)
			}
		}
		names := make([]string, len(objectPrototypeNames))
		for index, name := range objectPrototypeNames {
			names[index] = regexpSpecial.ReplaceAllLiteralString(name, `\$0`)
		}
		patternProperties := sessionformat.NewObject("^(?:"+strings.Join(names, "|")+")$", sessionformat.NewObject())
		schema := sessionformat.NewObject(
			"type", "object",
			"properties", properties,
			"additionalProperties", sessionformat.NewObject("type", "null"),
			"patternProperties", patternProperties,
		)
		if len(required) > 0 {
			schema.Set("required", required)
		}
		return schema
	}
	return sessionformat.NewObject("const", value)
}

// nullableSchema adds or removes null acceptance. A type list stays
// deduplicated because a wrapped projection may already accept null.
func nullableSchema(core sessionformat.Value, accepts bool) sessionformat.Value {
	if boolean, ok := core.(bool); ok {
		if accepts {
			if boolean {
				return true
			}
			return sessionformat.NewObject("type", "null")
		}
		if !boolean {
			return false
		}
		return sessionformat.NewObject("not", sessionformat.NewObject("type", "null"))
	}
	object, ok := objectValue(core)
	if !ok {
		return core
	}
	raw, hasType := object.Get("type")
	if !hasType {
		if accepts {
			return sessionformat.NewObject("anyOf", []sessionformat.Value{object, sessionformat.NewObject("type", "null")})
		}
		return copyObject(object, "not", sessionformat.NewObject("type", "null"))
	}
	types := schemaTypeNames(raw)
	var next []string
	if accepts {
		seen := map[string]bool{}
		for _, name := range types {
			if !seen[name] {
				seen[name] = true
				next = append(next, name)
			}
		}
		if !seen["null"] {
			next = append(next, "null")
		}
	} else {
		for _, name := range types {
			if name != "null" {
				next = append(next, name)
			}
		}
	}
	if len(next) == 0 {
		return false
	}
	result := copyObject(object)
	if len(next) == 1 {
		result.Set("type", next[0])
	} else {
		values := make([]sessionformat.Value, len(next))
		for index, name := range next {
			values[index] = name
		}
		result.Set("type", values)
	}
	return result
}

// expressionAnnotationKeys are the annotations lifted above a value
// position's `anyOf`.
var expressionAnnotationKeys = []string{"title", "description", "default", "$comment", "x-cordis"}

// expressions adds expression alternatives only at config VALUE positions, not
// at property names or applicator branches.
func expressions(schema sessionformat.Value, valuePosition, enabled bool) sessionformat.Value {
	if boolean, ok := schema.(bool); ok {
		if !valuePosition || !enabled || !boolean {
			return boolean
		}
		return sessionformat.NewObject("anyOf", []sessionformat.Value{
			true, sessionformat.NewObject("$ref", "#/$defs/loaderExpression"),
		})
	}
	object, ok := objectValue(schema)
	if !ok {
		return schema
	}
	result := copyObject(object)
	if properties, ok := valueAt(object, "properties"); ok {
		if fields, isFields := objectValue(properties); isFields {
			next := sessionformat.NewObject()
			for _, key := range fields.Keys() {
				child, _ := fields.Get(key)
				next.Set(key, expressions(child, true, enabled))
			}
			result.Set("properties", next)
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		if child, ok := object.Get(key); ok {
			if boolean, isBoolean := child.(bool); isBoolean && !boolean {
				result.Set(key, false)
			} else {
				result.Set(key, expressions(child, true, enabled))
			}
		}
	}
	if child, ok := object.Get("propertyNames"); ok {
		result.Set("propertyNames", expressions(child, false, false))
	}
	if prefix, ok := valueAt(object, "prefixItems"); ok {
		if items, isItems := prefix.([]sessionformat.Value); isItems {
			next := make([]sessionformat.Value, len(items))
			for index, item := range items {
				next[index] = expressions(item, true, enabled)
			}
			result.Set("prefixItems", next)
		}
	}
	if branches, ok := valueAt(object, "anyOf"); ok {
		if items, isItems := branches.([]sessionformat.Value); isItems {
			next := make([]sessionformat.Value, len(items))
			for index, item := range items {
				next[index] = expressions(item, false, enabled)
			}
			result.Set("anyOf", next)
		}
	}
	if negated, ok := object.Get("not"); ok {
		result.Set("not", expressions(negated, false, false))
	}
	if !valuePosition || !enabled {
		return result
	}
	annotations := sessionformat.NewObject()
	for _, key := range expressionAnnotationKeys {
		if value, ok := result.Get(key); ok {
			annotations.Set(key, value)
			result.Delete(key)
		}
	}
	annotations.Set("anyOf", []sessionformat.Value{result, sessionformat.NewObject("$ref", "#/$defs/loaderExpression")})
	return annotations
}

// validateVolatilePlacement checks native volatile containment without
// evaluating values or invoking unresolved lazy builders.
func validateVolatilePlacement(node *projectNode, path string, blocked bool, seen map[*schemastery.Schema]map[bool]bool) error {
	schema := node.schema
	states, ok := seen[schema]
	if !ok {
		states = map[bool]bool{}
		seen[schema] = states
	}
	if states[blocked] {
		return nil
	}
	states[blocked] = true
	meta := viewMeta(node)
	volatile := meta.flag("volatile")
	if volatile && blocked {
		return fmt.Errorf("%s: volatile fields require a fixed object path without an enclosing volatile field", path)
	}
	nested := blocked || volatile
	for _, key := range schema.DictKeys {
		if err := validateVolatilePlacement(&projectNode{schema: schema.Dict[key]}, path+"/"+key, nested, seen); err != nil {
			return err
		}
	}
	if schema.SKey != nil {
		if err := validateVolatilePlacement(&projectNode{schema: schema.SKey}, path+"/keys", true, seen); err != nil {
			return err
		}
	}
	if schema.Inner != nil && (schema.Type != "lazy" || schema.Inner.Type != "") {
		if err := validateVolatilePlacement(&projectNode{schema: schema.Inner}, path+"/inner", true, seen); err != nil {
			return err
		}
	}
	for index, child := range schema.List {
		if err := validateVolatilePlacement(&projectNode{schema: child}, path+"/"+strconv.Itoa(index), true, seen); err != nil {
			return err
		}
	}
	return nil
}

// withVolatile marks a projection's schema volatile (`x-cordis.volatile`).
func withVolatile(projection *nodeProjection) *nodeProjection {
	object, ok := objectValue(projection.schema)
	if !ok {
		return projection
	}
	merged := sessionformat.NewObject()
	if existing, ok := valueAt(object, "x-cordis"); ok {
		if fields, isFields := objectValue(existing); isFields {
			for _, key := range fields.Keys() {
				value, _ := fields.Get(key)
				merged.Set(key, value)
			}
		}
	}
	merged.Set("volatile", true)
	return &nodeProjection{
		schema:         copyObject(object, "x-cordis", merged),
		acceptsMissing: projection.acceptsMissing,
		exact:          projection.exact,
		recursive:      projection.recursive,
		effectful:      projection.effectful,
		mutating:       projection.mutating,
	}
}

// propagatesLazyMetadata reports whether merging a lazy node's metadata onto
// its resolved inner schema may affect schemas shared with other visits.
func propagatesLazyMetadata(outer, inner *metaView) bool {
	for _, key := range []string{"required", "default", "min", "max", "step", "pattern", "loose", "volatile"} {
		if !outer.has(key) || inner.has(key) {
			continue
		}
		value, _ := outer.get(key)
		switch key {
		case "required", "loose", "volatile":
			if truthy(value) {
				return true
			}
		default:
			if value != nil {
				return true
			}
		}
	}
	return false
}

// truthy is JavaScript truthiness for the values schemastery metadata holds.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case int:
		return typed != 0
	}
	return true
}

// hasAnyKeyConstraint reports whether a dict key schema constrains its keys.
func hasAnyKeyConstraint(meta *schemastery.Meta) bool {
	if meta == nil {
		return false
	}
	for _, key := range []string{"min", "max", "pattern"} {
		if value, ok := meta.Get(key); ok && value != nil {
			return true
		}
	}
	return false
}

func isPositiveInfinity(meta *metaView, key string) bool {
	number, isNumber, present := meta.number(key)
	return present && isNumber && math.IsInf(number, 1)
}

func isNegativeInfinity(meta *metaView, key string) bool {
	number, isNumber, present := meta.number(key)
	return present && isNumber && math.IsInf(number, -1)
}

func isInteger(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && value == math.Trunc(value)
}

func isZeroModulo(value, divisor float64) bool {
	if divisor == 0 {
		return false
	}
	remainder := math.Mod(value, divisor)
	return math.Abs(remainder) < 1e-9
}

// descriptionDefault picks the string `meta.description` falls back to
// (`description.en ?? description[”] ?? Object.values(description)[0]`).
func descriptionDefault(description any) string {
	object, ok := objectValue(anyValue(description))
	if !ok {
		return ""
	}
	if value, ok := object.Get("en"); ok {
		if text, isText := value.(string); isText {
			return text
		}
	}
	if value, ok := object.Get(""); ok {
		if text, isText := value.(string); isText {
			return text
		}
	}
	for _, key := range object.Keys() {
		value, _ := object.Get(key)
		if text, isText := value.(string); isText {
			return text
		}
	}
	return ""
}

// anyValue converts an annotation value to the ordered JSON model, ignoring
// conversion failures (the caller reports them separately).
func anyValue(value any) sessionformat.Value {
	if object, ok := value.(*sessionformat.Object); ok {
		return object
	}
	converted, err := toJSONValue(value)
	if err != nil {
		return nil
	}
	return converted
}

// jsRegExpSource renders a pattern the way JavaScript's
// `RegExp.prototype.source` does: an unescaped `/` prints as `\\/`.
func jsRegExpSource(source string) string {
	if !strings.Contains(source, "/") {
		return source
	}
	var out strings.Builder
	escaped := false
	for _, r := range source {
		switch {
		case escaped:
			out.WriteRune(r)
			escaped = false
		case r == '\\':
			out.WriteRune(r)
			escaped = true
		case r == '/':
			out.WriteString(`\/`)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// uniqueStrings drops duplicates, keeping first-seen order.
func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
