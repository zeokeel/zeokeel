package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/invopop/jsonschema"
)

// Schema 是 DSL 中内嵌的 JSON Schema 2020-12（对象的 spec.schema、字段、流转 input、Action input/output）
// 及其平台扩展关键字（第 5.5.2、5.5.3 节）。允许 / 禁止的关键字由校验第 3 步按原始 JSON 检查，
// 因此本类型只包含允许的关键字。
type Schema struct {
	SchemaURI string `json:"$schema,omitempty"`

	Type        string       `json:"type,omitempty" jsonschema:"enum=string,enum=number,enum=integer,enum=boolean,enum=array,enum=object"`
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Format      string       `json:"format,omitempty" jsonschema:"enum=date,enum=date-time,enum=time,enum=uuid,enum=email,enum=uri"`
	Enum        []any        `json:"enum,omitempty"`
	OneOf       []EnumOption `json:"oneOf,omitempty"`

	MinLength *int   `json:"minLength,omitempty" jsonschema:"minimum=0"`
	MaxLength *int   `json:"maxLength,omitempty" jsonschema:"minimum=0"`
	Pattern   string `json:"pattern,omitempty"`

	Minimum          *json.Number `json:"minimum,omitempty"`
	Maximum          *json.Number `json:"maximum,omitempty"`
	ExclusiveMinimum *json.Number `json:"exclusiveMinimum,omitempty"`
	ExclusiveMaximum *json.Number `json:"exclusiveMaximum,omitempty"`
	MultipleOf       *json.Number `json:"multipleOf,omitempty"`

	MinItems    *int    `json:"minItems,omitempty" jsonschema:"minimum=0"`
	MaxItems    *int    `json:"maxItems,omitempty" jsonschema:"minimum=0"`
	UniqueItems *bool   `json:"uniqueItems,omitempty"`
	Items       *Schema `json:"items,omitempty"`

	Default  any   `json:"default,omitempty"`
	ReadOnly *bool `json:"readOnly,omitempty"`
	Examples []any `json:"examples,omitempty"`

	Required   []string   `json:"required,omitempty"`
	Properties Properties `json:"properties,omitempty"`

	XID          string           `json:"x-zeokeel-id,omitempty" jsonschema_description:"字段的稳定 ID（fld_ 前缀）"`
	XType        LogicalType      `json:"x-zeokeel-type,omitempty" jsonschema_description:"逻辑类型，见第 5.5.4 节"`
	XPrecision   *int             `json:"x-zeokeel-precision,omitempty" jsonschema:"minimum=1,maximum=1000"`
	XScale       *int             `json:"x-zeokeel-scale,omitempty" jsonschema:"minimum=0,maximum=1000"`
	XRef         *RefSpec         `json:"x-zeokeel-ref,omitempty"`
	XFile        *FileSpec        `json:"x-zeokeel-file,omitempty"`
	XLookup      *Lookup          `json:"x-zeokeel-lookup,omitempty" jsonschema_description:"带值：从关联记录拷贝字段值（ADR-064）"`
	XFormula     string           `json:"x-zeokeel-formula,omitempty" jsonschema_description:"同行计算公式（CEL）"`
	XRollup      *Rollup          `json:"x-zeokeel-rollup,omitempty"`
	XAutonumber  *Autonumber      `json:"x-zeokeel-autonumber,omitempty"`
	XSensitive   *bool            `json:"x-zeokeel-sensitive,omitempty"`
	XEncrypted   *bool            `json:"x-zeokeel-encrypted,omitempty" jsonschema_description:"P2：字段值加密存储，等值过滤经盲索引（第 5.5.10 节）"`
	XDB          *DBSpec          `json:"x-zeokeel-db,omitempty"`
	XValidations []ValidationRule `json:"x-zeokeel-validations,omitempty"`
	XUI          *UIHint          `json:"x-zeokeel-ui,omitempty"`
	XTitles      Titles           `json:"x-zeokeel-titles,omitempty" jsonschema_description:"多语言显示名：BCP 47 语言标记 → 显示名，缺省回落 title"`
}

// JSONSchemaExtend 允许额外的键：禁止或未知的关键字由校验第 3 步给出更具体的错误。
func (Schema) JSONSchemaExtend(s *jsonschema.Schema) { s.AdditionalProperties = nil }

// EnumOption 是 oneOf 形式枚举的一项：只允许 const、title、description。
type EnumOption struct {
	Const       any    `json:"const" jsonschema:"required"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// JSONSchemaExtend 允许额外的键：由校验第 3 步报告 "oneOf 的每一项只允许 const、title、description"。
func (EnumOption) JSONSchemaExtend(s *jsonschema.Schema) { s.AdditionalProperties = nil }

// RefSpec 是 x-zeokeel-ref。
type RefSpec struct {
	Object   string `json:"object" jsonschema:"required"`
	App      string `json:"app,omitempty" jsonschema_description:"跨应用时的目标应用 key（P1）"`
	OnDelete string `json:"onDelete,omitempty" jsonschema:"enum=restrict,enum=setNull,enum=cascade" jsonschema_description:"默认 restrict"`
	// Match 是级联选择（第 5.5.3 节，ADR-051）：<目标对象字段> → <本对象字段>，录入时候选记录的目标字段须等于本记录的字段值。
	Match map[string]string `json:"match,omitempty" jsonschema_description:"级联选择：<目标对象字段>: <本对象字段>"`
}

// CrossApp 报告引用是否指向应用 key 以外的其他应用（第 5.5.3 节；app 为空或等于本应用 key 时是同应用引用）。
func (r *RefSpec) CrossApp(key string) bool { return r.App != "" && r.App != key }

// Lookup 是 x-zeokeel-lookup（ADR-064）：创建时或 ref 改变时，从 ref 指向的记录（或组成明细的父记录）拷贝字段值。
type Lookup struct {
	Ref      string `json:"ref" jsonschema:"required" jsonschema_description:"本对象的 ref 字段名，或 parent"`
	Field    string `json:"field" jsonschema:"required" jsonschema_description:"目标记录的字段名"`
	Editable *bool  `json:"editable,omitempty" jsonschema_description:"默认 true；false 时为只读快照"`
}

// IsEditable 报告带出的值是否允许用户修改（默认 true）。
func (l *Lookup) IsEditable() bool { return l.Editable == nil || *l.Editable }

// LookupParent 是 x-zeokeel-lookup.ref 中表示组成明细父记录的保留值。
const LookupParent = "parent"

// FileSpec 是 x-zeokeel-file。
type FileSpec struct {
	Accept   []string `json:"accept,omitempty" jsonschema_description:"MIME 列表"`
	MaxSize  string   `json:"maxSize,omitempty" jsonschema_description:"如 20MiB"`
	MaxCount *int     `json:"maxCount,omitempty" jsonschema:"minimum=1" jsonschema_description:"multifile 的最大数量，默认 20"`
}

// Rollup 是 x-zeokeel-rollup（第 5.5.6 节）。
type Rollup struct {
	Relation  string `json:"relation" jsonschema:"required"`
	Aggregate string `json:"aggregate" jsonschema:"required,enum=count,enum=sum,enum=min,enum=max,enum=avg"`
	Field     string `json:"field,omitempty"`
	Filter    string `json:"filter,omitempty" jsonschema_description:"CEL 可翻译子集，变量 child"`
	Mode      string `json:"mode,omitempty" jsonschema:"enum=sync,enum=async"`
}

// Autonumber 是 x-zeokeel-autonumber。
type Autonumber struct {
	Format string `json:"format" jsonschema:"required" jsonschema_description:"如 OPP-{yyyy}-{seq:6}"`
	Reset  string `json:"reset,omitempty" jsonschema:"enum=never,enum=yearly,enum=monthly"`
}

// DBSpec 是 x-zeokeel-db。Column 禁止使用，保留仅为报错提示。
type DBSpec struct {
	NotNull *bool  `json:"notNull,omitempty"`
	Column  string `json:"column,omitempty" jsonschema_description:"禁止使用：物理列名一律等于字段名"`
}

// UIHint 是 x-zeokeel-ui。
type UIHint struct {
	Widget      string `json:"widget,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Help        string `json:"help,omitempty"`
	// Location 与 Watermark 是设备控件的参数（ADR-098，ui_device.go）。
	Location  *UILocation `json:"location,omitempty" jsonschema_description:"widget: location 的参数"`
	Watermark []string    `json:"watermark,omitempty" jsonschema_description:"widget: camera 的照片水印：time、user、location"`
	// Currency 是金额字段的币种（ADR-128，ui_device.go）。
	Currency string `json:"currency,omitempty" jsonschema_description:"money 字段的币种：ISO 4217 三位大写代码，缺省 CNY"`
}

// ValidationRule 是 CEL 校验规则（第 5.5.5 节）。
type ValidationRule struct {
	Rule              string `json:"rule" jsonschema:"required"`
	Message           string `json:"message" jsonschema:"required"`
	MessageExpression string `json:"messageExpression,omitempty"`
	Reason            string `json:"reason,omitempty" jsonschema:"enum=FieldValueInvalid,enum=FieldValueRequired,enum=FieldValueForbidden,enum=FieldValueDuplicate"`
	FieldPath         string `json:"fieldPath,omitempty"`
	OptionalOldSelf   *bool  `json:"optionalOldSelf,omitempty"`
	When              string `json:"when,omitempty" jsonschema:"enum=create,enum=update,enum=always"`
}

// Property 是 properties 中的一项。
type Property struct {
	Name   string
	Schema *Schema
}

// Properties 是保持 DSL 中顺序的 properties（字段顺序决定列顺序和默认表单顺序）。
type Properties []Property

// Get 返回名为 name 的属性；不存在时返回 nil。
func (ps Properties) Get(name string) *Schema {
	for _, p := range ps {
		if p.Name == name {
			return p.Schema
		}
	}
	return nil
}

// Names 返回属性名列表。
func (ps Properties) Names() []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

// UnmarshalJSON 按出现顺序解码。
func (ps *Properties) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("properties 应为对象")
	}
	*ps = (*ps)[:0]
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		s := new(Schema)
		if err := decodeJSON(raw, s); err != nil {
			return fmt.Errorf("properties.%s: %w", kt, err)
		}
		*ps = append(*ps, Property{Name: kt.(string), Schema: s})
	}
	_, err = dec.Token()
	return err
}

// MarshalJSON 按顺序编码。
func (ps Properties) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, p := range ps {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(p.Name)
		buf.Write(k)
		buf.WriteByte(':')
		v, err := json.Marshal(p.Schema)
		if err != nil {
			return nil, err
		}
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// JSONSchema 让生成的 Schema 把 properties 描述为 "键 → Schema" 的对象。
func (Properties) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 "object",
		AdditionalProperties: &jsonschema.Schema{Ref: "#/$defs/Schema"},
	}
}

// decodeJSON 以 UseNumber 解码 JSON，保留数字字面量。
func decodeJSON(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(v)
}

// IsReadOnly 报告 readOnly 是否为 true。
func (s *Schema) IsReadOnly() bool { return s.ReadOnly != nil && *s.ReadOnly }

// IsSensitive 报告 x-zeokeel-sensitive 是否为 true。
func (s *Schema) IsSensitive() bool { return s.XSensitive != nil && *s.XSensitive }

// IsEncrypted 报告 x-zeokeel-encrypted 是否为 true（第 5.5.10 节）。
func (s *Schema) IsEncrypted() bool { return s.XEncrypted != nil && *s.XEncrypted }

// IsComputed 报告字段是否为计算字段（公式、汇总、自动编号）。
func (s *Schema) IsComputed() bool {
	return s.XFormula != "" || s.XRollup != nil || s.XAutonumber != nil || s.XType == TypeAutonumber
}
