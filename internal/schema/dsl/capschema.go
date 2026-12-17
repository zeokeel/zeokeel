package dsl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/invopop/jsonschema"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// MaxInputSchemaBytes 是 inputSchema 序列化后的上限（第 10.4.3 节）。
const MaxInputSchemaBytes = 8 * 1024

// ErrInputSchemaTooLarge 表示去掉字段级 description 后 inputSchema 仍超过 8 KB。
var ErrInputSchemaTooLarge = errors.New("inputSchema 序列化后超过 8 KB")

// DecimalPattern 是 decimal / money 在接口中的字符串格式。
const DecimalPattern = `^-?\d+(\.\d+)?$`

// FieldAlias 是别名保留期内的旧字段名（第 10.4.3 节）。
type FieldAlias struct {
	Old string
	New string
}

// InputSchema 是生成的能力 inputSchema。
type InputSchema struct {
	JSON json.RawMessage
	// DescriptionsStripped 为 true 时，因超过 8 KB 去掉了字段级 description；
	// 原描述在 Details 中（字段名 → 描述），由 catalog_describe 返回（第 10.9.2 节）。
	DescriptionsStripped bool
	Details              map[string]string
}

type inputBuilder struct {
	props    []*namedSchema
	required []string
}

type namedSchema struct {
	name string
	s    *jsonschema.Schema
}

func (b *inputBuilder) add(name string, s *jsonschema.Schema, required bool) {
	b.props = append(b.props, &namedSchema{name, s})
	if required {
		b.required = append(b.required, name)
	}
}

// build 序列化并执行 8 KB 规则。
func (b *inputBuilder) build() (*InputSchema, error) {
	out := &InputSchema{Details: map[string]string{}}
	enc := func() []byte {
		props := jsonschema.NewProperties()
		for _, p := range b.props {
			props.Set(p.name, p.s)
		}
		s := &jsonschema.Schema{Version: JSONSchemaDialect, Type: "object", Properties: props,
			Required: b.required, AdditionalProperties: jsonschema.FalseSchema}
		return marshalCompact(s)
	}
	j := enc()
	if len(j) > MaxInputSchemaBytes {
		out.DescriptionsStripped = true
		for _, p := range b.props {
			if p.s.Description != "" {
				out.Details[p.name] = p.s.Description
				p.s.Description = ""
			}
		}
		j = enc()
		if len(j) > MaxInputSchemaBytes {
			return nil, fmt.Errorf("%w（%d 字节）", ErrInputSchemaTooLarge, len(j))
		}
	}
	out.JSON = j
	return out, nil
}

func marshalCompact(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// inCreate 报告字段是否出现在 create / update 输入中：非计算字段、非状态机字段。
func inCreate(o *Object, name string, s *Schema) bool {
	if s.IsComputed() {
		return false
	}
	if sm := o.Spec.StateMachine; sm != nil && sm.Field == name {
		return false
	}
	return true
}

func idSchema(title string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Format: "uuid", Title: title}
}

func rowVersionSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "integer", Minimum: json.Number("1"), Title: "行版本",
		Description: "读取记录时得到的 row_version，用于乐观并发控制"}
}

func idempotencySchema() *jsonschema.Schema {
	max := uint64(128)
	return &jsonschema.Schema{Type: "string", MaxLength: &max, Title: "幂等键",
		Description: "可选；同一幂等键的重复调用返回第一次的结果"}
}

func addAliases(b *inputBuilder, o *Object, aliases []FieldAlias, include func(string) bool) {
	for _, a := range aliases {
		f := o.Field(a.New)
		if f == nil || !include(a.New) {
			continue
		}
		s := ParamFieldSchema(f, false)
		s.Deprecated = true
		s.Description = "已更名为 " + a.New
		b.add(a.Old, s, false)
	}
}

// CreateInputSchema 生成 <app>.<obj>.create 的 inputSchema（第 10.4.3 节）。
func CreateInputSchema(o *Object, aliases []FieldAlias) (*InputSchema, error) {
	b := &inputBuilder{}
	req := boolSet(o.Spec.Schema.Required...)
	include := func(n string) bool { f := o.Field(n); return f != nil && inCreate(o, n, f) }
	for _, p := range o.Spec.Schema.Properties {
		if inCreate(o, p.Name, p.Schema) {
			// 有默认值的字段不必传：写入管道第 7 步先填默认值，第 10 步再校验必填（第 5.5.4、10.4.3 节）
			b.add(p.Name, ParamFieldSchema(p.Schema, true), req[p.Name] && p.Schema.Default == nil)
		}
	}
	addAliases(b, o, aliases, include)
	b.add("idempotency_key", idempotencySchema(), false)
	return b.build()
}

// UpdateInputSchema 生成 update 的 inputSchema：{id, row_version, ...字段（全部可选）}。
func UpdateInputSchema(o *Object, aliases []FieldAlias) (*InputSchema, error) {
	b := &inputBuilder{}
	b.add("id", idSchema("记录 ID"), true)
	b.add("row_version", rowVersionSchema(), true)
	include := func(n string) bool { f := o.Field(n); return f != nil && inCreate(o, n, f) }
	for _, p := range o.Spec.Schema.Properties {
		if inCreate(o, p.Name, p.Schema) {
			b.add(p.Name, ParamFieldSchema(p.Schema, true), false)
		}
	}
	addAliases(b, o, aliases, include)
	b.add("idempotency_key", idempotencySchema(), false)
	return b.build()
}

// TransitionInputSchema 生成流转的 inputSchema：{id, row_version, ...requiredFields, ...input 的属性, comment?}。
func TransitionInputSchema(o *Object, t *Transition, aliases []FieldAlias) (*InputSchema, error) {
	b := &inputBuilder{}
	b.add("id", idSchema("记录 ID"), true)
	b.add("row_version", rowVersionSchema(), true)
	seen := map[string]bool{}
	for _, n := range t.RequiredFields {
		if f := o.Field(n); f != nil && !seen[n] {
			seen[n] = true
			b.add(n, ParamFieldSchema(f, true), true)
		}
	}
	if t.Input != nil {
		req := boolSet(t.Input.Required...)
		for _, p := range t.Input.Properties {
			if !seen[p.Name] {
				seen[p.Name] = true
				b.add(p.Name, ParamFieldSchema(p.Schema, true), req[p.Name])
			}
		}
	}
	addAliases(b, o, aliases, func(n string) bool { return seen[n] })
	b.add("comment", &jsonschema.Schema{Type: "string", Title: "备注"}, false)
	b.add("idempotency_key", idempotencySchema(), false)
	return b.build()
}

// ActionInputSchema 生成 Action 的 inputSchema：对象级动作为 {id, ...input 的属性}；mutation 另带 idempotency_key。
func ActionInputSchema(a *Action) (*InputSchema, error) {
	b := &inputBuilder{}
	if a.Spec.Object != "" {
		b.add("id", idSchema("记录 ID"), true)
	}
	if in := a.Spec.Input; in != nil {
		req := boolSet(in.Required...)
		for _, p := range in.Properties {
			b.add(p.Name, ParamFieldSchema(p.Schema, true), req[p.Name])
		}
	}
	if a.Spec.Kind == "mutation" {
		b.add("idempotency_key", idempotencySchema(), false)
	}
	return b.build()
}

// RecordOutputSchema 生成对象记录的 outputSchema（第 10.4.4 节）：系统列与全部字段，全部可选，
// 不设 additionalProperties: false。
func RecordOutputSchema(o *Object) (json.RawMessage, error) {
	props := jsonschema.NewProperties()
	for _, c := range naming.SystemColumns {
		if c == "_calc_rev" {
			continue
		}
		props.Set(c, systemColumnSchema(c))
	}
	for _, p := range o.Spec.Schema.Properties {
		s := ParamFieldSchema(p.Schema, true)
		s.Default = nil
		lt, _ := p.Schema.LogicalType()
		if lt == TypeRef {
			ref := jsonschema.NewProperties()
			ref.Set("id", &jsonschema.Schema{Type: "string", Format: "uuid"})
			ref.Set("title", &jsonschema.Schema{Type: "string"})
			s = &jsonschema.Schema{Title: s.Title, Description: s.Description, AnyOf: []*jsonschema.Schema{
				{Type: "string", Format: "uuid"},
				{Type: "object", Properties: ref},
			}}
			if p.Schema.XRef != nil && p.Schema.XRef.App != "" {
				// 跨应用引用的 expand 无权读取时为 null（第 5.5.3 节）
				s.AnyOf = append(s.AnyOf, &jsonschema.Schema{Type: "null"})
			}
		}
		props.Set(p.Name, s)
	}
	props.Set("_truncated", &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "string"},
		Description: "在列表中被截断为 500 字符的长文本字段"})
	return marshalCompact(&jsonschema.Schema{Version: JSONSchemaDialect, Type: "object", Properties: props}), nil
}

func systemColumnSchema(c string) *jsonschema.Schema {
	switch c {
	case "row_version":
		return &jsonschema.Schema{Type: "integer", Title: "行版本"}
	case "created_at", "updated_at", "deleted_at":
		return &jsonschema.Schema{Type: "string", Format: "date-time"}
	}
	return &jsonschema.Schema{Type: "string", Format: "uuid"}
}

func uintPtr(p *int) *uint64 {
	if p == nil || *p < 0 {
		return nil
	}
	u := uint64(*p)
	return &u
}

func numPtr(n *json.Number) json.Number {
	if n == nil {
		return ""
	}
	return *n
}

// ParamFieldSchema 把 DSL 字段转换为能力接口中的 JSON Schema：按第 5.5.4 节 "JSON 表示"，
// 去掉 x-zeokeel-* 扩展；withDesc 为 true 时 description 由 title + description + 枚举含义组成。
func ParamFieldSchema(f *Schema, withDesc bool) *jsonschema.Schema {
	lt, _ := f.LogicalType()
	s := &jsonschema.Schema{Title: f.Title, Default: f.Default, Examples: f.Examples}
	if withDesc {
		s.Description = fieldDescription(f)
	}
	str := func() {
		s.MinLength, s.MaxLength, s.Pattern = uintPtr(f.MinLength), uintPtr(f.MaxLength), f.Pattern
	}
	num := func() {
		s.Minimum, s.Maximum = numPtr(f.Minimum), numPtr(f.Maximum)
		s.ExclusiveMinimum, s.ExclusiveMaximum, s.MultipleOf = numPtr(f.ExclusiveMinimum), numPtr(f.ExclusiveMaximum), numPtr(f.MultipleOf)
	}
	arr := func(items *jsonschema.Schema) {
		s.Type, s.Items = "array", items
		s.MinItems, s.MaxItems = uintPtr(f.MinItems), uintPtr(f.MaxItems)
		s.UniqueItems = f.UniqueItems != nil && *f.UniqueItems
	}
	enumOf := func(src *Schema) []any {
		vals := src.EnumValues()
		out := make([]any, len(vals))
		for i, v := range vals {
			out[i] = v
		}
		return out
	}
	switch lt {
	case TypeDecimal, TypeMoney:
		if f.Type == "number" {
			s.Type = "number"
			num()
		} else {
			s.Type, s.Pattern = "string", DecimalPattern
		}
	case TypeEnum:
		s.Type, s.Enum = "string", enumOf(f)
	case TypeMultienum:
		arr(&jsonschema.Schema{Type: "string", Enum: enumOf(f)})
	case TypeUser, TypeDepartment, TypeRef, TypeFile:
		s.Type, s.Format = "string", "uuid"
	case TypeMultiuser, TypeMultiref, TypeMultifile:
		arr(&jsonschema.Schema{Type: "string", Format: "uuid"})
	case TypeJSON:
		s.Type = "object"
	default:
		s.Type, s.Format = f.Type, f.Format
		switch f.Type {
		case "string":
			str()
		case "number", "integer":
			num()
		case "object":
			// 参数 Schema 中的嵌套对象
			if len(f.Properties) > 0 {
				props := jsonschema.NewProperties()
				for _, p := range f.Properties {
					props.Set(p.Name, ParamFieldSchema(p.Schema, withDesc))
				}
				s.Properties, s.Required = props, f.Required
			}
		case "array":
			if f.Items != nil {
				arr(ParamFieldSchema(f.Items, false))
			}
		}
	}
	if s.Type == "string" && lt != TypeDecimal && lt != TypeMoney {
		str()
	}
	return s
}

// fieldDescription 组合 title、description 与枚举含义。
func fieldDescription(f *Schema) string {
	parts := []string{}
	if f.Title != "" {
		parts = append(parts, f.Title)
	}
	if f.Description != "" {
		parts = append(parts, f.Description)
	}
	src := f
	if f.Type == "array" && f.Items != nil {
		src = f.Items
	}
	if len(src.OneOf) > 0 {
		opts := make([]string, 0, len(src.OneOf))
		for _, o := range src.OneOf {
			if o.Title != "" {
				opts = append(opts, fmt.Sprintf("%v=%s", o.Const, o.Title))
			} else {
				opts = append(opts, fmt.Sprint(o.Const))
			}
		}
		parts = append(parts, "可选值："+strings.Join(opts, "、"))
	}
	return strings.Join(parts, "。")
}
