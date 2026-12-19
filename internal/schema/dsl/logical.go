package dsl

import "fmt"

// LogicalType 是字段的逻辑类型 x-zeokeel-type（第 5.5.4 节）。
type LogicalType string

const (
	TypeText       LogicalType = "text"
	TypeLongtext   LogicalType = "longtext"
	TypeRichtext   LogicalType = "richtext"
	TypeInteger    LogicalType = "integer"
	TypeDecimal    LogicalType = "decimal"
	TypeMoney      LogicalType = "money"
	TypePercent    LogicalType = "percent"
	TypeBoolean    LogicalType = "boolean"
	TypeDate       LogicalType = "date"
	TypeDatetime   LogicalType = "datetime"
	TypeTime       LogicalType = "time"
	TypeEnum       LogicalType = "enum"
	TypeMultienum  LogicalType = "multienum"
	TypeUser       LogicalType = "user"
	TypeMultiuser  LogicalType = "multiuser"
	TypeDepartment LogicalType = "department"
	TypeRef        LogicalType = "ref"
	TypeMultiref   LogicalType = "multiref"
	TypeFile       LogicalType = "file"
	TypeMultifile  LogicalType = "multifile"
	TypeEmail      LogicalType = "email"
	TypePhone      LogicalType = "phone"
	TypeURL        LogicalType = "url"
	TypeJSON       LogicalType = "json"
	TypeAutonumber LogicalType = "autonumber"
)

// AllLogicalTypes 按第 5.5.4 节表格顺序列出全部逻辑类型。
var AllLogicalTypes = []LogicalType{TypeText, TypeLongtext, TypeRichtext, TypeInteger, TypeDecimal, TypeMoney,
	TypePercent, TypeBoolean, TypeDate, TypeDatetime, TypeTime, TypeEnum, TypeMultienum, TypeUser, TypeMultiuser,
	TypeDepartment, TypeRef, TypeMultiref, TypeFile, TypeMultifile, TypeEmail, TypePhone, TypeURL, TypeJSON,
	TypeAutonumber}

// LogicalTypeInfo 是第 5.5.4 节类型表的一行。
type LogicalTypeInfo struct {
	JSONType  string // JSON Schema type
	Format    string // 要求的 format；空表示不要求
	ItemsUUID bool   // array 类型的元素为 uuid
	PGType    string // PG 列类型；decimal/money 为默认精度；空表示不建列（multiref、multifile）
	CELType   string // CEL 中的类型
	Widget    string // 默认界面控件（标识符）
}

// LogicalTypes 是 "数据写到哪里" 的唯一依据（第 5.5.4 节）。
// bounded: 只读常量表，初始化后不再写入。
var LogicalTypes = map[LogicalType]LogicalTypeInfo{
	TypeText:       {JSONType: "string", PGType: "text", CELType: "string", Widget: "input"},
	TypeLongtext:   {JSONType: "string", PGType: "text", CELType: "string", Widget: "textarea"},
	TypeRichtext:   {JSONType: "string", PGType: "text", CELType: "string", Widget: "richtext"},
	TypeInteger:    {JSONType: "integer", PGType: "bigint", CELType: "int", Widget: "number"},
	TypeDecimal:    {JSONType: "string", PGType: "numeric(18,6)", CELType: "double", Widget: "number"},
	TypeMoney:      {JSONType: "string", PGType: "numeric(18,2)", CELType: "double", Widget: "money"},
	TypePercent:    {JSONType: "number", PGType: "numeric(9,6)", CELType: "double", Widget: "percent"},
	TypeBoolean:    {JSONType: "boolean", PGType: "boolean", CELType: "bool", Widget: "switch"},
	TypeDate:       {JSONType: "string", Format: "date", PGType: "date", CELType: "timestamp", Widget: "date"},
	TypeDatetime:   {JSONType: "string", Format: "date-time", PGType: "timestamptz", CELType: "timestamp", Widget: "datetime"},
	TypeTime:       {JSONType: "string", Format: "time", PGType: "time", CELType: "string", Widget: "time"},
	TypeEnum:       {JSONType: "string", PGType: "text", CELType: "string", Widget: "select"},
	TypeMultienum:  {JSONType: "array", PGType: "text[]", CELType: "list(string)", Widget: "multiselect"},
	TypeUser:       {JSONType: "string", Format: "uuid", PGType: "uuid", CELType: "string", Widget: "user"},
	TypeMultiuser:  {JSONType: "array", ItemsUUID: true, PGType: "uuid[]", CELType: "list(string)", Widget: "multiuser"},
	TypeDepartment: {JSONType: "string", Format: "uuid", PGType: "uuid", CELType: "string", Widget: "department"},
	TypeRef:        {JSONType: "string", Format: "uuid", PGType: "uuid", CELType: "string", Widget: "record"},
	TypeMultiref:   {JSONType: "array", ItemsUUID: true, CELType: "list(string)", Widget: "multirecord"},
	TypeFile:       {JSONType: "string", Format: "uuid", PGType: "uuid", CELType: "string", Widget: "upload"},
	TypeMultifile:  {JSONType: "array", ItemsUUID: true, CELType: "list(string)", Widget: "multiupload"},
	TypeEmail:      {JSONType: "string", Format: "email", PGType: "text", CELType: "string", Widget: "email"},
	TypePhone:      {JSONType: "string", PGType: "text", CELType: "string", Widget: "phone"},
	TypeURL:        {JSONType: "string", Format: "uri", PGType: "text", CELType: "string", Widget: "url"},
	TypeJSON:       {JSONType: "object", PGType: "jsonb", CELType: "map", Widget: "json"},
	TypeAutonumber: {JSONType: "string", PGType: "text", CELType: "string", Widget: "readonly"},
}

// Known 报告 t 是否为已定义的逻辑类型。
func (t LogicalType) Known() bool {
	_, ok := LogicalTypes[t]
	return ok
}

// LogicalType 返回字段的逻辑类型：显式给出的 x-zeokeel-type，或按第 5.5.4 节推断规则推出的类型。
// 无法推断时 ok 为 false。
func (s *Schema) LogicalType() (LogicalType, bool) {
	if s.XType != "" {
		return s.XType, true
	}
	switch s.Type {
	case "string":
		switch s.Format {
		case "date":
			return TypeDate, true
		case "date-time":
			return TypeDatetime, true
		case "time":
			return TypeTime, true
		case "email":
			return TypeEmail, true
		case "uri":
			return TypeURL, true
		case "uuid":
			if s.XRef != nil {
				return TypeRef, true
			}
			return "", false
		}
		if len(s.OneOf) > 0 || len(s.Enum) > 0 {
			return TypeEnum, true
		}
		return TypeText, true
	case "integer":
		return TypeInteger, true
	case "number":
		return TypeDecimal, true
	case "boolean":
		return TypeBoolean, true
	case "object":
		return TypeJSON, true
	}
	return "", false
}

// PrecisionScale 返回 decimal / money 的精度与小数位（默认 decimal (18,6)、money (18,2)）。
func (s *Schema) PrecisionScale() (int, int) {
	lt, _ := s.LogicalType()
	p, sc := 18, 6
	if lt == TypeMoney {
		sc = 2
	}
	if s.XPrecision != nil {
		p = *s.XPrecision
	}
	if s.XScale != nil {
		sc = *s.XScale
	}
	return p, sc
}

// PGType 返回字段的 PG 列类型；无法确定类型或不建列（multiref、multifile）时返回空串。
func (s *Schema) PGType() string {
	lt, ok := s.LogicalType()
	if !ok {
		return ""
	}
	if lt == TypeDecimal || lt == TypeMoney {
		p, sc := s.PrecisionScale()
		return fmt.Sprintf("numeric(%d,%d)", p, sc)
	}
	return LogicalTypes[lt].PGType
}
