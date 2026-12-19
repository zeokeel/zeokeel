// Package adopt 实现已有数据库的接入（P2，规格第 10.9.6 节）：读取已有业务表的结构，生成带
// <api-group>/external 注解的只读 Object 草稿；以及第 3 步 "迁入" 时把外部对象改写为普通对象草稿。
// 接入不执行任何 DDL、不建系统列；生成结果只是草稿文本，由管理员审阅后经 <app>.dsl.draft.save 保存。
package adopt

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// ConnLocal 是表示平台库本身的连接名（第 10.9.6 节）。
const ConnLocal = "local"

// 注解名（不含 "<api-group>/" 前缀）。
const (
	AnnotationExternal    = dsl.AnnotationExternal    // "<连接名>.<schema>.<表>"
	AnnotationExternalKey = dsl.AnnotationExternalKey // 主键列名
)

// ReadOnlyVerbs 是外部对象保留的生成动词；其余动词全部写入 capabilities.disabled（第 10.9.6 节）。
var ReadOnlyVerbs = dsl.ExternalReadOnlyVerbs

// DisabledVerbs 返回外部对象必须禁用的生成动词（第 5.5.9 节顺序）。
func DisabledVerbs() []string { return dsl.ExternalDisabledVerbs() }

// ErrNotAdoptable 表示表不能接入（没有单列主键、名称不合法、没有可接入的列等），错误消息给出原因。
var ErrNotAdoptable = errors.New("表不能接入")

// Table 是 introspect 读到的已有表结构。
type Table struct {
	Schema     string
	Name       string
	Comment    string
	PrimaryKey []string // 主键列，按键内顺序；没有主键时为空
	Columns    []Column // 按 attnum 顺序
}

// Column 是一列。类型信息取自 pg_type（域类型已解析为基础类型）。
type Column struct {
	Name       string
	Type       string // format_type() 的结果，如 "character varying(20)"，用于报告
	TypeName   string // pg_type.typname，如 varchar、int8、numeric、_text
	TypeKind   byte   // pg_type.typtype：b 基础、e 枚举、c 复合、r 范围……
	IsArray    bool
	NotNull    bool
	Comment    string
	Length     int // varchar / bpchar 的长度；无限制为 -1
	Precision  int // numeric 的精度；无限制为 -1
	Scale      int // numeric 的小数位；无限制为 -1
	EnumLabels []string
}

func (c *Column) typeText() string {
	if c.Type != "" {
		return c.Type
	}
	return c.TypeName
}

// Options 是生成参数。
type Options struct {
	APIGroup   string // 本部署的 API 组名（必填）
	Connection string // 连接名（必填）；ConnLocal 表示平台库本身
	ObjectName string // 对象名；为空时取表名
}

// Skipped 是未接入的列或表及原因。
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Result 是一张表的生成结果。
type Result struct {
	Table    string      // 表名
	Name     string      // 对象名
	Object   *dsl.Object // 类型化的对象草稿
	YAML     []byte      // 对象草稿（单个 YAML 文档）
	Skipped  []Skipped   // 跳过的列
	Warnings []string
}

// pkTypes 是可作为外部对象 id 的主键类型。
// bounded: 只读常量表，初始化后不再写入。
var pkTypes = map[string]bool{"uuid": true, "int2": true, "int4": true, "int8": true, "text": true, "varchar": true}

// titleCandidates 是 titleField 的优先名称。
var titleCandidates = []string{"name", "title", "subject", "display_name", "label"}

// Generate 按第 10.9.6 节的规则为表生成只读外部对象草稿。不能接入时返回包装 ErrNotAdoptable 的错误。
func Generate(t *Table, opts Options) (*Result, error) {
	if err := naming.CheckAPIGroup(opts.APIGroup); err != nil {
		return nil, fmt.Errorf("adopt: %w", err)
	}
	if opts.Connection == "" || strings.Contains(opts.Connection, ".") {
		return nil, fmt.Errorf("adopt: 连接名 %q 不合法（不能为空或包含 \".\"）", opts.Connection)
	}
	notAdoptable := func(format string, a ...any) error {
		return fmt.Errorf("%w：%s.%s：%s", ErrNotAdoptable, t.Schema, t.Name, fmt.Sprintf(format, a...))
	}
	if strings.Contains(t.Schema, ".") || strings.Contains(t.Name, ".") {
		return nil, notAdoptable("schema 名或表名包含 \".\"")
	}
	name := opts.ObjectName
	if name == "" {
		name = t.Name
	}
	if err := naming.CheckAPIName(name); err != nil {
		return nil, notAdoptable("对象名不合法，请指定对象名：%v", err)
	}
	if naming.IsReservedDomainName(name) {
		return nil, notAdoptable("对象名 %q 是保留名，请指定对象名", name)
	}
	if len(t.PrimaryKey) != 1 {
		return nil, notAdoptable("需要单列主键")
	}
	key := t.PrimaryKey[0]
	var pk *Column
	for i := range t.Columns {
		if t.Columns[i].Name == key {
			pk = &t.Columns[i]
		}
	}
	if pk == nil || pk.IsArray || !pkTypes[pk.TypeName] {
		typ := ""
		if pk != nil {
			typ = pk.typeText()
		}
		return nil, notAdoptable("主键类型 %s 不支持（只支持 uuid、smallint、integer、bigint、text、varchar）", typ)
	}

	res := &Result{Table: t.Name, Name: name}
	schema := &dsl.Schema{SchemaURI: dsl.JSONSchemaDialect, Type: "object"}
	for i := range t.Columns {
		c := &t.Columns[i]
		if c.Name == key {
			continue
		}
		if err := checkFieldName(c.Name); err != nil {
			res.Skipped = append(res.Skipped, Skipped{Name: c.Name, Reason: err.Error()})
			continue
		}
		f, warn, reason := mapColumn(c)
		if f == nil {
			res.Skipped = append(res.Skipped, Skipped{Name: c.Name, Reason: reason})
			continue
		}
		if warn != "" {
			res.Warnings = append(res.Warnings, warn)
		}
		f.Title, f.Description = splitComment(c.Comment, c.Name)
		schema.Properties = append(schema.Properties, dsl.Property{Name: c.Name, Schema: f})
		if c.NotNull {
			schema.Required = append(schema.Required, c.Name)
		}
	}
	if len(schema.Properties) == 0 {
		return nil, notAdoptable("除主键外没有可接入的列")
	}

	o := &dsl.Object{}
	o.APIVersion = dsl.APIVersion(opts.APIGroup, "v1")
	o.Kind = dsl.KindObject
	o.Metadata.Name = name
	o.Metadata.Title, o.Metadata.Description = splitComment(t.Comment, t.Name)
	o.Metadata.Annotations = map[string]string{
		opts.APIGroup + "/" + AnnotationExternal:    opts.Connection + "." + t.Schema + "." + t.Name,
		opts.APIGroup + "/" + AnnotationExternalKey: key,
	}
	o.Spec.TitleField = pickTitleField(schema.Properties)
	o.Spec.Schema = schema
	o.Spec.Capabilities = &dsl.ObjectCapabilities{Disabled: DisabledVerbs()}
	res.Object = o
	y, err := marshalYAML(o)
	if err != nil {
		return nil, err
	}
	res.YAML = y
	return res, nil
}

// checkFieldName 检查列名能否作为字段 api_name（第 00 章；系统列名、PG 系统列名、以 "_" 开头的名称不可用）。
func checkFieldName(n string) error {
	if naming.IsReservedFieldName(n) {
		return fmt.Errorf("列名 %q 是系统列名或保留名", n)
	}
	if err := naming.CheckAPIName(n); err != nil {
		return err
	}
	return nil
}

func intPtr(n int) *int { return &n }

// mapColumn 按第 10.9.6 节的类型映射表生成字段；不支持时返回 nil 与原因。
func mapColumn(c *Column) (f *dsl.Schema, warning, reason string) {
	if c.IsArray {
		return nil, "", fmt.Sprintf("不支持的类型 %s（数组）", c.typeText())
	}
	if c.TypeKind == 'e' {
		f := &dsl.Schema{Type: "string"}
		for _, l := range c.EnumLabels {
			f.OneOf = append(f.OneOf, dsl.EnumOption{Const: l, Title: l})
		}
		return f, "", ""
	}
	switch c.TypeName {
	case "text":
		return &dsl.Schema{Type: "string"}, "", ""
	case "varchar", "bpchar":
		f := &dsl.Schema{Type: "string"}
		if c.Length > 0 {
			f.MaxLength = intPtr(c.Length)
		}
		return f, "", ""
	case "uuid":
		return &dsl.Schema{Type: "string"}, "", "" // 不能推断为 user / department / file / ref
	case "int2", "int4", "int8":
		return &dsl.Schema{Type: "integer"}, "", ""
	case "numeric":
		if c.Precision > 0 && c.Scale >= 0 && c.Scale <= c.Precision {
			return &dsl.Schema{Type: "string", XType: dsl.TypeDecimal, XPrecision: intPtr(c.Precision), XScale: intPtr(c.Scale)}, "", ""
		}
		return &dsl.Schema{Type: "number"}, "", ""
	case "float4", "float8":
		return &dsl.Schema{Type: "number"}, "", ""
	case "bool":
		return &dsl.Schema{Type: "boolean"}, "", ""
	case "date":
		return &dsl.Schema{Type: "string", Format: "date"}, "", ""
	case "timestamptz":
		return &dsl.Schema{Type: "string", Format: "date-time"}, "", ""
	case "timestamp":
		return &dsl.Schema{Type: "string", Format: "date-time"},
			fmt.Sprintf("列 %s 为不带时区的 timestamp，按应用时区解释", c.Name), ""
	case "time":
		return &dsl.Schema{Type: "string", Format: "time"}, "", ""
	case "json", "jsonb":
		return &dsl.Schema{Type: "object"}, "", ""
	}
	return nil, "", fmt.Sprintf("不支持的类型 %s", c.typeText())
}

// splitComment 把注释拆为标题（第一行）与说明（其余行）；没有注释时标题为 fallback。
func splitComment(comment, fallback string) (title, description string) {
	comment = strings.TrimSpace(comment)
	if comment == "" {
		return fallback, ""
	}
	first, rest, _ := strings.Cut(comment, "\n")
	first = strings.TrimSpace(first)
	if first == "" {
		first = fallback
	}
	return first, strings.TrimSpace(rest)
}

// pickTitleField：依次取 titleCandidates 中的 text 字段，否则第一个 text 字段，否则第一个字段。
func pickTitleField(props dsl.Properties) string {
	isText := func(s *dsl.Schema) bool {
		lt, ok := s.LogicalType()
		return ok && lt == dsl.TypeText
	}
	for _, n := range titleCandidates {
		if s := props.Get(n); s != nil && isText(s) {
			return n
		}
	}
	for _, p := range props {
		if isText(p.Schema) {
			return p.Name
		}
	}
	return props[0].Name
}

// marshalYAML 把资源序列化为 YAML（键顺序与 Go 类型的字段顺序一致）。
func marshalYAML(v any) ([]byte, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("adopt: 序列化对象: %w", err)
	}
	y, err := yaml.JSONToYAML(j)
	if err != nil {
		return nil, fmt.Errorf("adopt: 转换为 YAML: %w", err)
	}
	return y, nil
}

// varcharLength 从 atttypmod 解出 varchar / bpchar 的长度；无限制时为 -1。
func varcharLength(typmod int) int {
	if typmod < 4 {
		return -1
	}
	return typmod - 4
}

// numericPrecisionScale 从 atttypmod 解出 numeric 的精度与小数位（小数位为 11 位有符号数，PG 15 起可为负）；
// 无限制时均为 -1。
func numericPrecisionScale(typmod int) (precision, scale int) {
	if typmod < 4 {
		return -1, -1
	}
	m := typmod - 4
	precision = (m >> 16) & 0xffff
	scale = m & 0x7ff
	if scale&0x400 != 0 {
		scale -= 0x800
	}
	return precision, scale
}

// SourceTypes 返回主键列与其余各列的 pg_type.typname（域类型已解析），供构建快照时填写数据管道模型中
// 外部对象的来源类型（data 按它决定列类型转换，第 10.9.6 节）。没有单列主键时 keyType 为空。
func SourceTypes(t *Table) (keyType string, columns map[string]string) {
	columns = map[string]string{}
	key := ""
	if len(t.PrimaryKey) == 1 {
		key = t.PrimaryKey[0]
	}
	for _, c := range t.Columns {
		if c.Name == key {
			keyType = c.TypeName
			continue
		}
		columns[c.Name] = c.TypeName
	}
	return keyType, columns
}
