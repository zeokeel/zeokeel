package naming

import "fmt"

// TableName 返回对象的物理表名：等于对象 api_name（第 6.3 节）。
func TableName(objectAPIName string) string { return objectAPIName }

// ColumnName 返回字段的物理列名：一律等于字段 api_name（第 5.5.3 节 x-zeokeel-db.column 禁止使用）。
func ColumnName(fieldAPIName string) string { return fieldAPIName }

// SysColumnFieldID 返回系统列在物理模型中的 FieldID（"sys:<名>"）。
func SysColumnFieldID(col string) string { return "sys:" + col }

// AppSchema 等返回应用的四个 schema 名（第 4.1 节）。
func AppSchema(key string) string   { return "app_" + key }
func SysSchema(key string) string   { return "app_" + key + "_sys" }
func TrashSchema(key string) string { return "app_" + key + "_trash" }
func BISchema(key string) string    { return "app_" + key + "_bi" }

// SysIndex 是系统默认索引的种类。
type SysIndex string

const (
	SysIndexOwner   SysIndex = "owner"
	SysIndexUpdated SysIndex = "upd"
	SysIndexCreated SysIndex = "crt"
)

// AutoKind 是自动生成索引 / 约束稳定 ID 的种类（第 6.4 节）。
type AutoKind string

const (
	AutoPK         AutoKind = "pk"
	AutoSysOwner   AutoKind = "sys_owner"
	AutoSysUpdated AutoKind = "sys_upd"
	AutoSysCreated AutoKind = "sys_crt"
	AutoFK         AutoKind = "fk"
	AutoGIN        AutoKind = "gin"
	AutoAutonumber AutoKind = "autonumber"
	AutoBlindIndex AutoKind = "bidx" // 加密字段的盲索引列与其索引（第 5.5.10 节）
)

// AutoID 返回自动生成的稳定 ID "auto:<kind>:<稳定 ID>"。
func AutoID(kind AutoKind, id string) string { return "auto:" + string(kind) + ":" + id }

// name 按 "<prefix><短码1>[_<短码2>]..." 拼接派生名，并断言不超过 63 字节。
func derive(prefix string, ids ...string) (string, error) {
	n := prefix
	for i, id := range ids {
		sc, err := ShortCode(id)
		if err != nil {
			return "", err
		}
		if i > 0 {
			n += "_"
		}
		n += sc
	}
	if len(n) > MaxIdentifierBytes {
		return "", fmt.Errorf("派生名 %q 超过 %d 字节", n, MaxIdentifierBytes)
	}
	return n, nil
}

// PrimaryKeyName 返回主键名 pk_<对象短码>。
func PrimaryKeyName(objectID string) (string, error) { return derive("pk_", objectID) }

// SysIndexName 返回系统默认索引名 ix_<对象短码>_sys_<owner|upd|crt>。
func SysIndexName(objectID string, k SysIndex) (string, error) {
	n, err := derive("ix_", objectID)
	if err != nil {
		return "", err
	}
	return n + "_sys_" + string(k), nil
}

// IndexName 返回 DSL 索引名：ix_ / ux_<对象短码>_<索引短码>。
func IndexName(objectID, indexID string, unique bool) (string, error) {
	if unique {
		return derive("ux_", objectID, indexID)
	}
	return derive("ix_", objectID, indexID)
}

// FKIndexName 返回自动 FK 索引名 ix_<对象短码>_<字段短码>。
func FKIndexName(objectID, fieldID string) (string, error) { return derive("ix_", objectID, fieldID) }

// GINIndexName 返回 GIN 索引名 gx_<对象短码>_<字段短码>（multiuser、multienum）。
func GINIndexName(objectID, fieldID string) (string, error) { return derive("gx_", objectID, fieldID) }

// AutonumberIndexName 返回自动编号唯一索引名 ux_<对象短码>_<字段短码>。
func AutonumberIndexName(objectID, fieldID string) (string, error) {
	return derive("ux_", objectID, fieldID)
}

// ForeignKeyName 返回外键名 fk_<对象短码>_<字段短码>。
func ForeignKeyName(objectID, fieldID string) (string, error) {
	return derive("fk_", objectID, fieldID)
}

// NotNullName 返回 NOT NULL 约束名 nn_<对象短码>_<字段短码>。
func NotNullName(objectID, fieldID string) (string, error) { return derive("nn_", objectID, fieldID) }

// RLSPolicyName 返回 RLS 策略名 rls_<对象短码>。
func RLSPolicyName(objectID string) (string, error) { return derive("rls_", objectID) }

// TransitionTriggerName 返回过渡触发器名（函数同名）tg_<对象短码>_<迁移短码>。
func TransitionTriggerName(objectID, migrationID string) (string, error) {
	return derive("tg_", objectID, migrationID)
}

// RollupFunctionName 返回汇总函数名 rollup_<对象短码>_<字段短码>（位于 app_<key>_sys）。
func RollupFunctionName(objectID, fieldID string) (string, error) {
	return derive("rollup_", objectID, fieldID)
}

// M2MTableName 返回中间表名 m2m_<对象短码>_<字段短码>。
func M2MTableName(objectID, fieldID string) (string, error) { return derive("m2m_", objectID, fieldID) }

// BlindIndexColumnName 返回加密字段的盲索引列名 _bidx_<字段短码>（第 5.5.10 节）。
func BlindIndexColumnName(fieldID string) (string, error) { return derive("_bidx_", fieldID) }

// BlindIndexName 返回盲索引列上的索引名 bx_<对象短码>_<字段短码>。
func BlindIndexName(objectID, fieldID string) (string, error) {
	return derive("bx_", objectID, fieldID)
}

// TrashColumnName 返回回收站中的列名 _trash_<字段短码>。
func TrashColumnName(fieldID string) (string, error) { return derive("_trash_", fieldID) }

// BackupTableName 返回迁移前备份表名 bak_<迁移短码>_<对象短码>（位于 app_<key>_trash）。
func BackupTableName(migrationID, objectID string) (string, error) {
	return derive("bak_", migrationID, objectID)
}

// MigColumnName 返回扩展-收缩新列名 _mig_<字段短码>_<迁移短码>（P2）。
func MigColumnName(fieldID, migrationID string) (string, error) {
	return derive("_mig_", fieldID, migrationID)
}

// BIViewName 返回对象的 BI 视图名（位于 app_<key>_bi）：等于对象 api_name。
func BIViewName(objectAPIName string) string { return objectAPIName }

// BIM2MViewName 返回 multiref 中间表的 BI 视图名 <对象>__<字段>；超过 63 字节时报错（第 6.18 节）。
func BIM2MViewName(objectAPIName, fieldAPIName string) (string, error) {
	n := objectAPIName + "__" + fieldAPIName
	if len(n) > MaxIdentifierBytes {
		return "", fmt.Errorf("BI 视图名 %q 为 %d 字节，超过 %d 字节，请缩短对象名或字段名", n, len(n), MaxIdentifierBytes)
	}
	return n, nil
}
