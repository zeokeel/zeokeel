package model

// External 描述外部对象的来源表（第 10.9.6 节）：查询直接读取该表，没有 id 以外的系统列、没有 RLS。
// 由 cmd/zeokeel 在构建快照时根据 DSL 注解与来源表结构（adopt.ReadTable）填写。
type External struct {
	Connection string // 连接名；local 表示平台库本身
	Schema     string
	Table      string
	Key        string // 主键列（映射为 id）
	KeyType    string // 主键列的 pg_type.typname：uuid、int2、int4、int8、text、varchar
	// Columns 是字段名 → 来源列的 pg_type.typname（域类型已解析）；缺失时按字段逻辑类型的列类型处理（不转换）。
	Columns map[string]string
}

// KeyCast 返回 get 与游标中比较主键使用的 PG 类型。
func (e *External) KeyCast() string {
	switch e.KeyType {
	case "uuid":
		return "uuid"
	case "int2":
		return "smallint"
	case "int4":
		return "integer"
	case "int8":
		return "bigint"
	}
	return "text"
}

// IsExternal 报告是否为外部对象。
func (o *Object) IsExternal() bool { return o.External != nil }

// externalSystemFields 是外部对象的系统列：只有 id（主键）。
var externalSystemFields = []*Field{systemFields[0]}

// sysFields 返回对象的系统列。
func (o *Object) sysFields() []*Field {
	if o.External != nil {
		return externalSystemFields
	}
	return systemFields
}
