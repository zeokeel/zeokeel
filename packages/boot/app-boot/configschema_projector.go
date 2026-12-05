// Port of DSH packages/boot/app-boot/src/config-schema/projector.ts: project
// native Schemastery input constraints into JSON Schema without executing
// their validators or transform callbacks.
//
// Every decision that is not decidable statically becomes an explicit
// limitation instead of an invented constraint, and the projected document
// says so under `x-cordis`.

package appboot

import (
	"fmt"
	"math"
	"strconv"

	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// loaderExpressionSchema is the definition value positions reference as
// `#/$defs/loaderExpression` (DSH LOADER_EXPRESSION_SCHEMA).
var loaderExpressionSchema = sessionformat.NewObject(
	"type", "object",
	"properties", sessionformat.NewObject("__jsExpr", sessionformat.NewObject("type", "string")),
	"required", []sessionformat.Value{"__jsExpr"},
	"description", "Inert representation of a YAML !!js scalar from the Cordis entry-list parser. "+
		"Its result is evaluated and validated only at runtime. Extra marker-object fields are ignored by interpolation.",
)

// LoaderExpressionSchema is DSH `LOADER_EXPRESSION_SCHEMA`, the `$defs` entry
// every value position references. Exported for the Cordis inspect Config
// provider, which embeds the same definition in its own documents.
func LoaderExpressionSchema() *sessionformat.Object { return loaderExpressionSchema }

// configProjection is one Config projection.
type configProjection struct {
	// Schema is the object-form root; value positions are wrapped in `anyOf`
	// with the loader-expression reference.
	Schema *sessionformat.Object
	// Definitions are the recursive and helper definitions the schema needs.
	Definitions *sessionformat.Object
	// AcceptsMissing is true, false, or "unknown".
	AcceptsMissing any
	Limitations    []string
}

// nodeProjection is one visited node's projection.
type nodeProjection struct {
	schema         sessionformat.Value
	acceptsMissing any
	exact          bool
	recursive      bool
	effectful      bool
	mutating       bool
}

// projectNode pairs a Schemastery node with the metadata view a visit uses
// (DSH's `node` and `{ ...node.meta }`); two nodes are the same cache entry
// exactly when they are the same pointer.
type projectNode struct {
	schema *schemastery.Schema
	meta   *metaView
	// virtual marks a metadata-overridden view (the lazy spread), which never
	// shares a cache entry with the node itself.
	virtual bool
}

// metaView is an ordered copy of one node's metadata (`{ ...node.meta }`).
type metaView struct {
	keys   []string
	values map[string]any
}

func newMetaView(meta *schemastery.Meta) *metaView {
	view := &metaView{values: map[string]any{}}
	if meta == nil {
		return view
	}
	for _, key := range meta.Keys() {
		if value, ok := meta.Get(key); ok {
			view.keys = append(view.keys, key)
			view.values[key] = value
		}
	}
	return view
}

func (m *metaView) clone() *metaView {
	out := &metaView{keys: append([]string(nil), m.keys...), values: make(map[string]any, len(m.values))}
	for key, value := range m.values {
		out.values[key] = value
	}
	return out
}

func (m *metaView) has(key string) bool {
	_, ok := m.values[key]
	return ok
}

func (m *metaView) get(key string) (any, bool) {
	value, ok := m.values[key]
	return value, ok
}

func (m *metaView) set(key string, value any) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

func (m *metaView) del(key string) {
	if _, ok := m.values[key]; !ok {
		return
	}
	delete(m.values, key)
	for index, existing := range m.keys {
		if existing == key {
			m.keys = append(m.keys[:index:index], m.keys[index+1:]...)
			break
		}
	}
}

// merge is `{ ...m, ...next }`.
func (m *metaView) merge(next *metaView) *metaView {
	out := m.clone()
	for _, key := range next.keys {
		out.set(key, next.values[key])
	}
	return out
}

func (m *metaView) flag(key string) bool {
	value, _ := m.values[key].(bool)
	return value
}

func (m *metaView) number(key string) (float64, bool, bool) {
	value, ok := m.values[key]
	if !ok {
		return 0, false, false
	}
	number, isNumber := toNumber(value)
	return number, isNumber, true
}

// toNumber mirrors JavaScript numeric coercion for the values schemastery
// stores in metadata.
func toNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	}
	return 0, false
}

// configProjector is one invocation-local projector.
type configProjector struct {
	portablePattern func(source, flags string) bool
	// builderResults memoises lazy builders; native resolution invokes each
	// builder once and later visits reuse the first result.
	builderResults map[*schemastery.Schema]*schemastery.Schema
	plain          map[*schemastery.Schema]*projectNode
	strict         map[*schemastery.Schema]*projectNode
}

// CreateConfigProjector returns a projector that projects one trusted native
// Config graph into the enclosing document's definitions.
func CreateConfigProjector() func(root *schemastery.Schema, prefix string) (*configProjection, error) {
	projector := &configProjector{
		portablePattern: createConfigPatternCheck(),
		builderResults:  map[*schemastery.Schema]*schemastery.Schema{},
		plain:           map[*schemastery.Schema]*projectNode{},
		strict:          map[*schemastery.Schema]*projectNode{},
	}
	return projector.project
}

// nodeFor is the cache identity for one node at one strictness.
func (p *configProjector) nodeFor(schema *schemastery.Schema, strict bool) *projectNode {
	cache := p.plain
	if strict {
		cache = p.strict
	}
	if node, ok := cache[schema]; ok {
		return node
	}
	node := &projectNode{schema: schema}
	cache[schema] = node
	return node
}

// project projects one node graph, returning the enclosing definitions.
func (p *configProjector) project(root *schemastery.Schema, prefix string) (*configProjection, error) {
	var limitations []string
	var metadataEffects []string
	definitions := sessionformat.NewObject()
	completed := map[*projectNode]*nodeProjection{}
	active := map[*projectNode]bool{}
	recursiveNames := map[*projectNode]string{}

	var visit func(node *projectNode, path string, strict bool) (*nodeProjection, error)
	visit = func(node *projectNode, path string, strict bool) (*nodeProjection, error) {
		key := node
		if strict && !node.virtual {
			key = p.nodeFor(node.schema, true)
		}
		if cached, ok := completed[key]; ok {
			return cached, nil
		}
		if active[key] {
			name, ok := recursiveNames[key]
			if !ok {
				name = prefix + "Recursive" + strconv.Itoa(len(recursiveNames))
				recursiveNames[key] = name
			}
			acceptsMissing := any("unknown")
			if node.schema.Type != "lazy" && viewMeta(node).flag("required") {
				acceptsMissing = false
			}
			return &nodeProjection{
				schema:         sessionformat.NewObject("$ref", "#/$defs/"+name),
				acceptsMissing: acceptsMissing,
				exact:          true,
				recursive:      true,
				effectful:      true,
				mutating:       true,
			}, nil
		}
		active[key] = true
		projection, err := p.visitNode(node, path, strict, visit, &limitations, &metadataEffects, definitions, recursiveNames)
		if err != nil {
			return nil, err
		}
		delete(active, key)
		if name, ok := recursiveNames[key]; ok {
			definitions.Set(name, projection.schema)
			projection = &nodeProjection{
				schema:         sessionformat.NewObject("$ref", "#/$defs/"+name),
				acceptsMissing: projection.acceptsMissing,
				exact:          projection.exact,
				recursive:      projection.recursive,
				effectful:      projection.effectful,
				mutating:       projection.mutating,
			}
		}
		completed[key] = projection
		return projection, nil
	}

	result, err := visit(p.nodeFor(root, false), "config", false)
	if err != nil {
		return nil, err
	}
	schema := expressions(result.schema, true, true)
	var rootSchema sessionformat.Value = schema
	if len(metadataEffects) > 0 {
		rootSchema = sessionformat.NewObject("anyOf", []sessionformat.Value{schema, sessionformat.NewObject()})
	}
	projectedDefinitions := sessionformat.NewObject()
	for _, name := range definitions.Keys() {
		value, _ := definitions.Get(name)
		projectedDefinitions.Set(name, expressions(value, false, true))
	}
	acceptsMissing := result.acceptsMissing
	if len(metadataEffects) > 0 {
		acceptsMissing = "unknown"
	}
	object, ok := objectValue(rootSchema)
	if !ok {
		object = sessionformat.NewObject()
	}
	return &configProjection{
		Schema:         object,
		Definitions:    projectedDefinitions,
		AcceptsMissing: acceptsMissing,
		Limitations:    uniqueStrings(limitations),
	}, nil
}

// viewMeta returns the metadata view a node's visit uses.
func viewMeta(node *projectNode) *metaView {
	if node.meta != nil {
		return node.meta
	}
	return newMetaView(node.schema.Meta())
}

// visitNode projects one node that is not already resolved.
func (p *configProjector) visitNode(
	node *projectNode,
	path string,
	strict bool,
	visit func(*projectNode, string, bool) (*nodeProjection, error),
	limitations, metadataEffects *[]string,
	definitions *sessionformat.Object,
	recursiveNames map[*projectNode]string,
) (*nodeProjection, error) {
	limitation := func(path, message string) string {
		text := path + ": " + message
		*limitations = append(*limitations, text)
		return text
	}
	schema := node.schema
	if schema.Type == "lazy" {
		inner := schema
		meta := viewMeta(node)
		if meta.flag("volatile") {
			meta = meta.clone()
			meta.set("volatile", false)
		}
		chain := map[*schemastery.Schema]bool{}
		var looseProjection *nodeProjection
		for inner.Type == "lazy" {
			cachedInner := inner.Inner != nil && inner.Inner.Type != ""
			if meta.flag("loose") {
				message := limitation(path, "lazy loose fallback can accept inputs rejected by its inner schema")
				if !cachedInner {
					*metadataEffects = append(*metadataEffects,
						limitation(path, "unresolved loose lazy metadata propagation may affect shared schemas"))
				}
				looseProjection = &nodeProjection{
					schema: sessionformat.NewObject("x-cordis", sessionformat.NewObject(
						"loose", true,
						"limitations", []sessionformat.Value{message},
					)),
					acceptsMissing: true,
					exact:          false,
					recursive:      false,
					effectful:      true,
					mutating:       false,
				}
				break
			}
			if chain[inner] {
				return nil, fmt.Errorf("%s: lazy cycle has no concrete schema", path)
			}
			chain[inner] = true
			var next *schemastery.Schema
			if cachedInner {
				next = inner.Inner
			} else if builderResult, ok := p.builderResults[inner]; ok {
				next = builderResult
			} else if inner.Builder != nil {
				next = inner.Builder()
				p.builderResults[inner] = next
			}
			if next == nil || next.Type == "" {
				return nil, fmt.Errorf("%s: lazy schema has no native builder result or resolved inner schema", path)
			}
			if !cachedInner && propagatesLazyMetadata(meta, newMetaView(next.Meta())) {
				*metadataEffects = append(*metadataEffects,
					limitation(path, "lazy metadata propagation may affect shared schemas; validation requires native execution"))
			}
			// Native lazy resolution merges outer metadata only when it first
			// invokes the builder.
			if cachedInner {
				meta = newMetaView(next.Meta())
			} else {
				meta = meta.merge(newMetaView(next.Meta()))
			}
			nextNode := &projectNode{schema: next, meta: meta, virtual: true}
			if err := validateVolatilePlacement(nextNode, path+"/lazy", true, map[*schemastery.Schema]map[bool]bool{}); err != nil {
				return nil, err
			}
			inner = next
		}
		var projection *nodeProjection
		if looseProjection != nil {
			projection = looseProjection
		} else {
			innerNode := &projectNode{schema: inner, meta: meta, virtual: true}
			projected, err := visit(innerNode, path+"/lazy", strict)
			if err != nil {
				return nil, err
			}
			projection = projected
		}
		if viewMeta(node).flag("volatile") {
			projection = withVolatile(projection)
		}
		return projection, nil
	}

	ownLimitations := []string{}
	inputLimitations := []string{}
	unsupported := false
	inputLimitation := func(message string) {
		inputLimitations = append(inputLimitations, message)
		ownLimitations = append(ownLimitations, limitation(path, message))
	}
	annotation := func(value any, name string) (sessionformat.Value, bool) {
		converted, err := toJSONValue(value)
		if err != nil {
			ownLimitations = append(ownLimitations, limitation(path+"/"+name, "annotation omitted: "+err.Error()))
			return nil, false
		}
		return converted, true
	}
	children := []*nodeProjection{}
	var child func(schema *schemastery.Schema, suffix string, childStrict bool) (*nodeProjection, error)
	child = func(schema *schemastery.Schema, suffix string, childStrict bool) (*nodeProjection, error) {
		if schema == nil {
			return nil, fmt.Errorf("%s: %s schema is missing %s", path, node.schema.Type, suffix)
		}
		result, err := visit(p.nodeFor(schema, childStrict), path+"/"+suffix, childStrict)
		if err != nil {
			return nil, err
		}
		children = append(children, result)
		return result, nil
	}
	meta := viewMeta(node).clone()
	for _, key := range []string{"min", "max", "step"} {
		number, isNumber, present := meta.number(key)
		if !present || isNumber {
			continue
		}
		// Native range checks default to [-Infinity, Infinity]; a -Infinity
		// origin still breaks step validation.
		_ = number
		step, _, hasStep := meta.number("step")
		inert := (key == "max" && isPositiveInfinity(meta, key)) ||
			(key == "min" && isNegativeInfinity(meta, key) && (!hasStep || step == 0))
		if !inert {
			inputLimitation("non-finite " + key + " constraint is omitted; native validation is required")
		}
		meta.del(key)
	}
	core := sessionformat.Value(true)
	var dictionaryValidation *sessionformat.Object
	switch schema.Type {
	case "any":
		core = true
	case "never":
		core = false
	case "const":
		if schema.Value == nil {
			core = false
			break
		}
		converted, err := toJSONValue(schema.Value)
		if err != nil {
			core = true
			inputLimitation("constant constraint requires native validation: " + err.Error())
			break
		}
		core = constantSchema(converted, func() {
			inputLimitation("object constant inherited-member comparison requires native validation")
		})
	case "boolean":
		core = sessionformat.NewObject("type", "boolean")
	case "string":
		core = sessionformat.NewObject("type", "string")
		stringCore := core.(*sessionformat.Object)
		if minimum, isNumber, present := meta.number("min"); present && !isNumber {
			// A non-numeric min is inert for native validation.
		} else if present {
			if minimum <= 1 {
				stringCore.Set("minLength", math.Max(0, math.Ceil(minimum)))
			} else {
				inputLimitation("UTF-16 minimum length requires native validation")
			}
		}
		if maximum, isNumber, present := meta.number("max"); present && !isNumber {
		} else if present {
			if maximum < 0 {
				core = false
			} else {
				limit := math.Floor(maximum)
				stringCore.Set("maxLength", limit)
				if limit > 0 {
					inputLimitation("UTF-16 maximum length requires native validation")
				}
			}
		}
		if pattern, present := meta.get("pattern"); present {
			if typed, ok := pattern.(*schemastery.Pattern); ok && typed != nil && core != false {
				if p.portablePattern(typed.Source, typed.Flags) {
					core.(*sessionformat.Object).Set("pattern", jsRegExpSource(typed.Source))
				} else {
					inputLimitation("regular-expression syntax or Unicode semantics require native validation")
				}
			}
		}
	case "number":
		core = sessionformat.NewObject("type", "number")
		numberCore := core.(*sessionformat.Object)
		if minimum, isNumber, present := meta.number("min"); present && isNumber {
			numberCore.Set("minimum", minimum)
		}
		if maximum, isNumber, present := meta.number("max"); present && isNumber {
			numberCore.Set("maximum", maximum)
		}
		if step, isNumber, present := meta.number("step"); present && isNumber && step != 0 {
			absolute := math.Abs(step)
			origin := float64(0)
			if minimum, isMinimumNumber, hasMinimum := meta.number("min"); hasMinimum && isMinimumNumber {
				origin = minimum
			}
			if !isInteger(absolute) || !isZeroModulo(origin, absolute) {
				inputLimitation("fractional or offset numeric step requires native validation")
			} else if absolute == 1 {
				numberCore.Set("type", "integer")
			} else {
				numberCore.Set("multipleOf", absolute)
			}
		}
	case "object":
		required := []sessionformat.Value{}
		properties := sessionformat.NewObject()
		for _, name := range schema.DictKeys {
			field := schema.Dict[name]
			projected, err := child(field, name, false)
			if err != nil {
				return nil, err
			}
			if projected.acceptsMissing == false {
				required = append(required, name)
			}
			properties.Set(name, projected.schema)
		}
		core = sessionformat.NewObject("type", "object", "properties", properties)
		if len(required) > 0 {
			core.(*sessionformat.Object).Set("required", required)
		}
	case "array":
		item, err := child(schema.Inner, "items", false)
		if err != nil {
			return nil, err
		}
		core = sessionformat.NewObject("type", "array", "items", item.schema)
		arrayCore := core.(*sessionformat.Object)
		if minimum, isNumber, present := meta.number("min"); present && isNumber {
			hasDefault := schema.Inner != nil && schema.Inner.Meta() != nil && schema.Inner.Meta().Default() != nil
			if !hasDefault {
				arrayCore.Set("minItems", math.Max(0, math.Ceil(minimum)))
			}
		}
		if maximum, isNumber, present := meta.number("max"); present && isNumber {
			if maximum < 0 {
				core = false
			} else {
				arrayCore.Set("maxItems", math.Floor(maximum))
			}
		}
	case "dict":
		values, err := child(schema.Inner, "values", false)
		if err != nil {
			return nil, err
		}
		core = sessionformat.NewObject("type", "object", "additionalProperties", values.schema)
		dictCore := core.(*sessionformat.Object)
		if schema.SKey != nil {
			keys, err := child(schema.SKey, "keys", false)
			if err != nil {
				return nil, err
			}
			totalString := schema.SKey.Type == "string" && !hasAnyKeyConstraint(schema.SKey.Meta())
			if !totalString && (strict || keys.effectful) {
				dictionaryValidation = sessionformat.NewObject("keySchema", keys.schema, "valueSchema", values.schema)
				core = sessionformat.NewObject("type", "object")
				if keys.effectful {
					inputLimitation("dictionary key normalization can overwrite unvalidated values; native validation is required")
				} else {
					inputLimitation("strict dictionary filtering and value validation require native validation")
				}
			} else {
				dictCore.Set("propertyNames", keys.schema)
			}
		}
	case "tuple":
		if schema.List == nil {
			return nil, fmt.Errorf("%s: tuple schema is missing its list", path)
		}
		values := make([]sessionformat.Value, len(schema.List))
		minimum := 0
		for index, item := range schema.List {
			projected, err := child(item, strconv.Itoa(index), false)
			if err != nil {
				return nil, err
			}
			values[index] = projected.schema
			if projected.acceptsMissing == false {
				minimum = index + 1
			}
		}
		tupleCore := sessionformat.NewObject("type", "array")
		if len(values) > 0 {
			tupleCore.Set("prefixItems", values)
		}
		if minimum > 0 {
			tupleCore.Set("minItems", float64(minimum))
		}
		core = tupleCore
	case "union":
		if schema.List == nil {
			return nil, fmt.Errorf("%s: union schema is missing its list", path)
		}
		variants := make([]*nodeProjection, len(schema.List))
		for index, item := range schema.List {
			projected, err := child(item, strconv.Itoa(index), strict)
			if err != nil {
				return nil, err
			}
			variants[index] = projected
		}
		mutatingEarlier := false
		for index := 0; index+1 < len(variants); index++ {
			if variants[index].mutating {
				mutatingEarlier = true
			}
		}
		if mutatingEarlier {
			core = true
			inputLimitation("earlier union branches may alter later validation inputs; native validation is required")
		} else if len(variants) > 0 {
			branches := make([]sessionformat.Value, len(variants))
			for index, variant := range variants {
				branches[index] = variant.schema
			}
			core = sessionformat.NewObject("anyOf", branches)
		} else {
			core = false
		}
	case "transform":
		input, err := child(schema.Inner, "input", true)
		if err != nil {
			return nil, err
		}
		core = input.schema
		inputLimitation("transform callback validation and normalization are not executed or projected")
	default:
		core = true
		unsupported = true
		inputLimitation("native schema type " + schema.Type + " is not statically projected")
	}
	if meta.flag("loose") {
		core = true
		inputLimitation("loose validation can replace invalid values with defaults")
	}
	recursive := false
	for _, value := range children {
		if value.recursive {
			recursive = true
		}
	}
	container := schema.Type == "object" || schema.Type == "array" || schema.Type == "dict" || schema.Type == "tuple"
	mutating := unsupported
	for _, value := range children {
		if value.mutating || (container && value.effectful) {
			mutating = true
		}
	}
	exact := len(inputLimitations) == 0
	for _, value := range children {
		if !value.exact {
			exact = false
		}
	}
	var fallback sessionformat.Value
	fallbackOK := false
	if defaultValue, present := meta.get("default"); present {
		fallback, fallbackOK = annotation(defaultValue, "default")
	}
	var acceptsMissing any = "unknown"
	hasDefault := false
	var defaultValue any
	if value, present := meta.get("default"); present {
		hasDefault = true
		defaultValue = value
	}
	switch {
	case meta.flag("required"):
		acceptsMissing = false
	case unsupported:
		acceptsMissing = "unknown"
	case !hasDefault || defaultValue == nil:
		acceptsMissing = true
	case !fallbackOK:
		acceptsMissing = "unknown"
	case recursive:
		acceptsMissing = "unknown"
		inputLimitation("recursive default validation cannot be decided statically")
	case !exact:
		acceptsMissing = "unknown"
	default:
		acceptsMissing = validateJSONSchema(core, fallback)
	}
	annotations := sessionformat.NewObject()
	if fallbackOK {
		annotations.Set("default", fallback)
	}
	native := sessionformat.NewObject()
	if description, ok := meta.get("description"); ok {
		if text, isText := description.(string); isText {
			annotations.Set("description", text)
		} else {
			if descriptions, ok := annotation(description, "description"); ok {
				native.Set("descriptions", descriptions)
				if text := descriptionDefault(description); text != "" {
					annotations.Set("description", text)
				}
			}
		}
	}
	if dictionaryValidation != nil {
		native.Set("dictionaryValidation", dictionaryValidation)
	}
	copyMeta := func(name string) {
		value, present := meta.get(name)
		if !present {
			return
		}
		if converted, ok := annotation(value, name); ok {
			native.Set(name, converted)
		}
	}
	for _, name := range []string{"role", "extra", "hidden", "disabled", "collapse", "link", "comment", "badges", "loose", "volatile"} {
		copyMeta(name)
	}
	if pattern, present := meta.get("pattern"); present {
		if typed, ok := pattern.(*schemastery.Pattern); ok && typed != nil && typed.Flags != "" {
			native.Set("patternFlags", typed.Flags)
		}
	}
	if schema.Type == "union" {
		native.Set("branchSelection", "first-success")
	}
	if acceptsMissing == "unknown" {
		native.Set("omissionValidation", "runtime")
	}
	if len(ownLimitations) > 0 {
		native.Set("type", schema.Type)
		for _, name := range []string{"min", "max", "step", "pattern"} {
			copyMeta(name)
		}
		values := make([]sessionformat.Value, len(ownLimitations))
		for index, message := range ownLimitations {
			values[index] = message
		}
		native.Set("limitations", values)
	}
	if native.Len() > 0 {
		annotations.Set("x-cordis", native)
	}
	input := nullableSchema(core, acceptsMissing != false)
	var inputObject *sessionformat.Object
	if boolean, isBoolean := input.(bool); isBoolean {
		if boolean {
			inputObject = sessionformat.NewObject()
		} else {
			inputObject = sessionformat.NewObject("not", sessionformat.NewObject())
		}
	} else {
		inputObject, _ = objectValue(input)
		if inputObject == nil {
			inputObject = sessionformat.NewObject()
		}
	}
	projectedSchema := sessionformat.NewObject()
	inputObject.Range(func(key string, value sessionformat.Value) bool {
		projectedSchema.Set(key, value)
		return true
	})
	annotations.Range(func(key string, value sessionformat.Value) bool {
		projectedSchema.Set(key, value)
		return true
	})
	effectful := unsupported || schema.Type == "transform" || meta.flag("loose")
	for _, value := range children {
		if value.effectful {
			effectful = true
		}
	}
	return &nodeProjection{
		schema:         projectedSchema,
		acceptsMissing: acceptsMissing,
		exact:          exact && acceptsMissing != "unknown",
		recursive:      recursive,
		effectful:      effectful,
		mutating:       mutating,
	}, nil
}
