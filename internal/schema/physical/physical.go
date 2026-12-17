// Package physical 定义物理模型（规格第 6.3 节）：DSL 中与存储有关的部分编译后的结果，
// 以 JSON 存在 app_<key>_sys.schema_snapshot.model 中；并实现从已校验 DSL 的编译。
package physical

import (
	"encoding/json"
	"fmt"
	"time"
)

// FormatVersion 是物理模型格式版本。
const FormatVersion = 1

// Column.Transition 的取值（第 6.3 节）。
const (
	TransitionActive      = "active"
	TransitionExpanding   = "expanding"
	TransitionBackfilling = "backfilling"
	TransitionMigrated    = "migrated"
)

// Model 是一个应用的物理模型。
type Model struct {
	App       string            `json:"app"`
	FormatVer int               `json:"formatVer"`
	Tables    map[string]*Table `json:"tables"`    // key = 对象稳定 ID
	M2M       map[string]*Table `json:"m2m"`       // key = 字段稳定 ID
	Functions []*Function       `json:"functions"` // app_<key>_sys 中的生成函数
	BIViews   []*View           `json:"biViews"`   // 6.18；未开启 BI 时为空
	// External 是外部对象（key = 对象稳定 ID，第 10.9.6 节）：没有表，不做漂移检测。
	External map[string]*ExternalTable `json:"external,omitempty"`
}

// Table 是一张业务表（或中间表）。
type Table struct {
	ObjectID    string        `json:"objectId"`
	Name        string        `json:"name"`
	Columns     []*Column     `json:"columns"` // 系统列在前，业务列按 DSL 顺序
	Indexes     []*Index      `json:"indexes"` // 含主键（Primary = true）
	ForeignKeys []*ForeignKey `json:"foreignKeys"`
	Policies    []*Policy     `json:"policies"`
	Triggers    []*Trigger    `json:"triggers"`
	CalcRev     int           `json:"calcRev"`
	// Aliases 是改名前的旧表名，在别名保留期内仍被接受（第 00 章术语 "别名保留期"、第 6.5 节第 3 条）。
	Aliases []Alias `json:"aliases,omitempty"`
	// RLS 为 true 时表 ENABLE 且 FORCE ROW LEVEL SECURITY（第 4.7、8.10 节）。
	RLS bool `json:"rls"`
	// AdoptFrom 只在迁入外部对象的那次编译中设置：新表的数据从该来源表复制（第 10.9.6 节）。
	AdoptFrom *ExternalTable `json:"adoptFrom,omitempty"`
}

// Column 是一列。
type Column struct {
	FieldID string  `json:"fieldId"` // 系统列为 "sys:<名>"
	Name    string  `json:"name"`
	PGType  string  `json:"pgType"` // 规范化后的类型，如 "numeric(18,2)"、"text[]"、"timestamptz"
	NotNull bool    `json:"notNull"`
	Default *string `json:"default,omitempty"` // SQL 表达式
	// NotNullConstraint 是业务列 NOT NULL 约束名 nn_<对象短码>_<字段短码>；系统列为空（PG 自动命名）。
	NotNullConstraint string `json:"notNullConstraint,omitempty"`
	Transition        string `json:"transition"`
	// Aliases 是改名前的旧列名（同 Table.Aliases）。
	Aliases []Alias `json:"aliases,omitempty"`
	// CalcDef 是计算字段（公式、汇总）定义的规范化文本；变化时表的 CalcRev + 1（第 6.3 节）。
	CalcDef string `json:"calcDef,omitempty"`
}

// Alias 是一个旧名与其保留截止时间。
type Alias struct {
	Name  string    `json:"name"`
	Until time.Time `json:"until"`
}

// activeAliases 返回 now 时仍在保留期内的别名；没有时返回 nil。
func activeAliases(as []Alias, now time.Time) []Alias {
	var out []Alias
	for _, a := range as {
		if now.Before(a.Until) {
			out = append(out, a)
		}
	}
	return out
}

// ActiveAliases 返回表在 now 时仍有效的别名。
func (t *Table) ActiveAliases(now time.Time) []Alias { return activeAliases(t.Aliases, now) }

// ActiveAliases 返回列在 now 时仍有效的别名。
func (c *Column) ActiveAliases(now time.Time) []Alias { return activeAliases(c.Aliases, now) }

// Index 是索引（含主键）。
type Index struct {
	ID      string   `json:"id"` // DSL 中的 idx_，或 "auto:<kind>:<稳定 ID>"
	Name    string   `json:"name"`
	Columns []string `json:"columns"` // 列名；降序为 "<列> DESC"
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary,omitempty"`
	Where   string   `json:"where,omitempty"` // 唯一索引固定为 "deleted_at IS NULL"
	Method  string   `json:"method"`          // btree | gin
	// NullsNotDistinct 为 true 时唯一索引中的 NULL 视为相同（NULLS NOT DISTINCT，ADR-065）。
	NullsNotDistinct bool `json:"nullsNotDistinct,omitempty"`
}

// ForeignKey 是外键。
type ForeignKey struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
	OnDelete   string   `json:"onDelete"` // RESTRICT
}

// Policy 是 RLS 策略（第 8.10 节）。
type Policy struct {
	Name      string   `json:"name"`
	Command   string   `json:"command"` // ALL
	Roles     []string `json:"roles"`
	Using     string   `json:"using"`
	WithCheck string   `json:"withCheck"`
}

// Trigger 是过渡触发器（第 6.9 节）。
type Trigger struct {
	Name     string `json:"name"`
	Function string `json:"function"`
}

// Function.Kind 的取值。
const (
	FunctionRollup = "rollup" // 汇总函数（第 7.7 节）
)

// Function 是 app_<key>_sys 中的生成函数。汇总函数 rollup_<对象短码>_<字段短码>(uuid) 的 Definition 是函数体
// （更新父记录的一条 UPDATE，参数为 $1）；完整的 CREATE OR REPLACE FUNCTION 由 ddl 生成。
type Function struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // rollup
	Definition string `json:"definition"`
	ObjectID   string `json:"objectId,omitempty"` // 汇总字段所在对象
	FieldID    string `json:"fieldId,omitempty"`  // 汇总字段
}

// View 是 BI 视图（第 6.18 节）。
type View struct {
	Name    string   `json:"name"`
	Source  string   `json:"source"` // 对象稳定 ID 或中间表字段 ID
	Columns []string `json:"columns"`
}

// Empty 返回空模型（应用创建时的快照 0）。
func Empty(key string) *Model {
	return &Model{App: key, FormatVer: FormatVersion, Tables: map[string]*Table{}, M2M: map[string]*Table{},
		Functions: []*Function{}, BIViews: []*View{}, External: map[string]*ExternalTable{}}
}

// Unmarshal 解码物理模型 JSON；格式版本不是当前版本时报错。
func Unmarshal(b []byte) (*Model, error) {
	var m Model
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("解码物理模型: %w", err)
	}
	if m.FormatVer != FormatVersion {
		return nil, fmt.Errorf("物理模型格式版本 %d 不受支持（当前 %d）", m.FormatVer, FormatVersion)
	}
	if m.Tables == nil {
		m.Tables = map[string]*Table{}
	}
	if m.M2M == nil {
		m.M2M = map[string]*Table{}
	}
	if m.Functions == nil {
		m.Functions = []*Function{}
	}
	if m.BIViews == nil {
		m.BIViews = []*View{}
	}
	if m.External == nil {
		m.External = map[string]*ExternalTable{}
	}
	return &m, nil
}

// TableByName 按表名查找业务表；不存在时返回 nil。
func (m *Model) TableByName(name string) *Table {
	for _, t := range m.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// Column 按名称返回列。
func (t *Table) Column(name string) *Column {
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ColumnByField 按字段稳定 ID 返回列。
func (t *Table) ColumnByField(fieldID string) *Column {
	for _, c := range t.Columns {
		if c.FieldID == fieldID {
			return c
		}
	}
	return nil
}

// Index 按稳定 ID 返回索引。
func (t *Table) Index(id string) *Index {
	for _, i := range t.Indexes {
		if i.ID == id {
			return i
		}
	}
	return nil
}

// ForeignKey 按稳定 ID 返回外键。
func (t *Table) ForeignKey(id string) *ForeignKey {
	for _, f := range t.ForeignKeys {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// DropExpiredAliases 去掉 now 时已期满的表别名与列别名（含多对多表），返回去掉的个数（别名期满清理，第 6.5 节）。
func (m *Model) DropExpiredAliases(now time.Time) int {
	n := 0
	drop := func(as []Alias) []Alias {
		keep := activeAliases(as, now)
		n += len(as) - len(keep)
		return keep
	}
	for _, ts := range []map[string]*Table{m.Tables, m.M2M} {
		for _, t := range ts {
			t.Aliases = drop(t.Aliases)
			for _, c := range t.Columns {
				c.Aliases = drop(c.Aliases)
			}
		}
	}
	return n
}
