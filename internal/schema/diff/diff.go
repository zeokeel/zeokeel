// Package diff 按稳定 ID 比较两个物理模型（以及对应的 DSL），得到变更操作（规格第 6.6.1 节第 3 步、第 6.6.2 节）。
package diff

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// Kind 是变更操作的种类（第 6.6.2 节操作表）。
type Kind string

const (
	CreateTable       Kind = "create_table"
	DropTable         Kind = "drop_table"
	RenameTable       Kind = "rename_table"
	AddColumn         Kind = "add_column"          // 可空
	AddColumnNotNull  Kind = "add_column_not_null" // notNull + 常量默认值
	DropColumn        Kind = "drop_column"
	RenameColumn      Kind = "rename_column"
	SetDefault        Kind = "set_default"
	DropDefault       Kind = "drop_default"
	AlterType         Kind = "alter_type"
	AddNotNull        Kind = "add_not_null" // 已有列
	DropNotNull       Kind = "drop_not_null"
	CreateIndex       Kind = "create_index"
	CreateUniqueIndex Kind = "create_unique_index"
	DropIndex         Kind = "drop_index"
	AddForeignKey     Kind = "add_foreign_key"
	DropForeignKey    Kind = "drop_foreign_key"
	AlterPolicy       Kind = "alter_policy"
	RemoveEnumOptions Kind = "remove_enum_options"
	CreateM2M         Kind = "create_m2m"
	DropM2M           Kind = "drop_m2m"
	NarrowType        Kind = "narrow_type"     // 列类型不变的逻辑类型收窄（text → enum、longtext → text），只需预检
	RecalcTable       Kind = "recalc_table"    // 计算字段新增或定义变化：发布后回填（第 6.11.1 节）
	CreateFunction    Kind = "create_function" // 汇总函数新增或定义变化：CREATE OR REPLACE（第 7.7 节）
	DropFunction      Kind = "drop_function"   // 汇总字段删除：删除汇总函数
	Unsupported       Kind = "unsupported"     // ref ↔ multiref 等不支持自动迁移的变更
)

// Op 是一个变更操作。指针字段指向目标模型（删除类操作指向当前模型）中的定义。
type Op struct {
	Kind     Kind   `json:"kind"`
	ObjectID string `json:"objectId,omitempty"`
	FieldID  string `json:"fieldId,omitempty"`
	Table    string `json:"table"`            // 目标表名（删除类为当前表名）
	Column   string `json:"column,omitempty"` // 目标列名（删除类为当前列名）
	OldName  string `json:"oldName,omitempty"`
	NewName  string `json:"newName,omitempty"`

	Target *physical.Table      `json:"target,omitempty"` // create_table / create_m2m / drop_table / drop_m2m
	Col    *physical.Column     `json:"col,omitempty"`
	OldCol *physical.Column     `json:"oldCol,omitempty"`
	Index  *physical.Index      `json:"index,omitempty"`
	FK     *physical.ForeignKey `json:"fk,omitempty"`
	Policy *physical.Policy     `json:"policy,omitempty"`
	// Function 是 create_function / drop_function 的汇总函数。
	Function *physical.Function `json:"function,omitempty"`

	NewTable  bool            `json:"newTable,omitempty"`  // 外键所在表是本次新建的
	NewColumn bool            `json:"newColumn,omitempty"` // 外键所在列是本次新增的
	CurTable  *physical.Table `json:"-"`                   // 当前模型中的表（已有表的操作）
	TargetT   *physical.Table `json:"-"`                   // 目标模型中的表（已有表的操作）

	Removed    []string        `json:"removed,omitempty"` // 被删除的枚举选项
	OldLogical dsl.LogicalType `json:"oldLogical,omitempty"`
	NewLogical dsl.LogicalType `json:"newLogical,omitempty"`
	Message    string          `json:"message,omitempty"`
	// Allowed / MaxLength：NarrowType 的预检条件（合法选项、text 的 maxLength）。
	Allowed   []string `json:"allowed,omitempty"`
	MaxLength int      `json:"maxLength,omitempty"`
	// Incoming 是删除对象时其他保留的表上指向它的外键（第 6.12 节：先删除）。
	Incoming []IncomingFK `json:"-"`
	// CalcRev 是 RecalcTable 的目标计算字段版本号。
	CalcRev int `json:"calcRev,omitempty"`
	// Definition 是删除字段（{"object","field","schema"}）或对象（{"source"}）时的 DSL 片段，写入 trash.definition 用于恢复。
	Definition json.RawMessage `json:"definition,omitempty"`
}

// IncomingFK 是表 Table 上指向被删除对象的外键。
type IncomingFK struct {
	Table *physical.Table
	FK    *physical.ForeignKey
}

// Input 是比较的输入。CurApp 为空表示当前没有已发布的 DSL（应用首次发布）。
type Input struct {
	Cur       *physical.Model
	Target    *physical.Model
	CurApp    *dsl.App
	TargetApp *dsl.App
}

// Diff 返回从 Cur 到 Target 的变更操作，顺序确定：
// 按目标表名处理新建与已有表；新表的外键、以及已有表上引用新表的外键在全部建表操作之后；然后是删除的表；最后是中间表。
func Diff(in Input) []Op {
	var ops, fkOps []Op
	tables := policyOrdered(sortedTables(in.Target.Tables), in.Cur)
	newTables := map[string]bool{} // 本次新建的表名：引用它们的外键必须等建表之后再加
	for _, tt := range tables {
		if in.Cur.Tables[tt.ObjectID] == nil {
			newTables[tt.Name] = true
		}
	}
	for _, tt := range tables {
		ct := in.Cur.Tables[tt.ObjectID]
		if ct == nil {
			ops = append(ops, Op{Kind: CreateTable, ObjectID: tt.ObjectID, Table: tt.Name, Target: tt})
			for _, fk := range tt.ForeignKeys {
				fkOps = append(fkOps, Op{Kind: AddForeignKey, ObjectID: tt.ObjectID, Table: tt.Name, Column: fk.Columns[0], FK: fk,
					NewTable: true, TargetT: tt})
			}
			continue
		}
		for _, o := range diffTable(in, ct, tt) {
			if o.Kind == AddForeignKey && o.FK != nil && newTables[o.FK.RefTable] {
				fkOps = append(fkOps, o)
				continue
			}
			ops = append(ops, o)
		}
	}
	ops = append(ops, fkOps...)
	for _, ct := range sortedTables(in.Cur.Tables) {
		if in.Target.Tables[ct.ObjectID] == nil {
			ops = append(ops, Op{Kind: DropTable, ObjectID: ct.ObjectID, Table: ct.Name, Target: ct, Definition: objectDefinition(in.CurApp, ct.ObjectID),
				Incoming: incoming(in, ct)})
		}
	}
	for _, id := range sortedKeys(in.Target.M2M) {
		if in.Cur.M2M[id] == nil {
			t := in.Target.M2M[id]
			op := Op{Kind: CreateM2M, ObjectID: t.ObjectID, FieldID: id, Table: t.Name, Target: t}
			if ct := in.Cur.Tables[t.ObjectID]; ct != nil && ct.ColumnByField(id) != nil {
				op = Op{Kind: Unsupported, ObjectID: t.ObjectID, FieldID: id, Table: t.Name, Message: "ref 与 multiref 之间的变更不支持自动迁移"}
			}
			ops = append(ops, op)
		}
	}
	for _, id := range sortedKeys(in.Cur.M2M) {
		if in.Target.M2M[id] == nil {
			t := in.Cur.M2M[id]
			op := Op{Kind: DropM2M, ObjectID: t.ObjectID, FieldID: id, Table: t.Name, Target: t, Definition: fieldDefinition(in.CurApp, t.ObjectID, id)}
			if tt := in.Target.Tables[t.ObjectID]; tt != nil && tt.ColumnByField(id) != nil {
				op = Op{Kind: Unsupported, ObjectID: t.ObjectID, FieldID: id, Table: t.Name, Message: "ref 与 multiref 之间的变更不支持自动迁移"}
			}
			ops = append(ops, op)
		}
	}
	return append(ops, functionOps(in)...)
}

// functionOps 比较汇总函数（按函数名，名字由稳定 ID 派生）：新增或定义变化时 create_function，删除时 drop_function。
// 函数体引用目标名字，因此排在全部操作（含改名）之后。
func functionOps(in Input) []Op {
	var ops []Op
	cur := map[string]*physical.Function{}
	for _, f := range in.Cur.Functions {
		cur[f.Name] = f
	}
	next := map[string]bool{}
	for _, f := range in.Target.Functions {
		next[f.Name] = true
		if c := cur[f.Name]; c != nil && c.Definition == f.Definition {
			continue
		}
		ops = append(ops, Op{Kind: CreateFunction, ObjectID: f.ObjectID, FieldID: f.FieldID, Table: tableName(in.Target, f.ObjectID), Function: f})
	}
	for _, f := range in.Cur.Functions {
		if !next[f.Name] {
			ops = append(ops, Op{Kind: DropFunction, ObjectID: f.ObjectID, FieldID: f.FieldID, Table: tableName(in.Cur, f.ObjectID), Function: f})
		}
	}
	return ops
}

func tableName(m *physical.Model, objectID string) string {
	if t := m.Tables[objectID]; t != nil {
		return t.Name
	}
	return ""
}

func diffTable(in Input, ct, tt *physical.Table) []Op {
	var ops []Op
	base := Op{ObjectID: tt.ObjectID, Table: tt.Name, CurTable: ct, TargetT: tt}
	mk := func(k Kind) Op { o := base; o.Kind = k; return o }
	if ct.Name != tt.Name {
		o := mk(RenameTable)
		o.OldName, o.NewName = ct.Name, tt.Name
		ops = append(ops, o)
	}
	newCols := map[string]bool{}
	for _, c := range tt.Columns {
		oc := ct.ColumnByField(c.FieldID)
		if oc == nil {
			k := AddColumn
			if c.NotNull {
				k = AddColumnNotNull
			}
			o := mk(k)
			o.FieldID, o.Column, o.Col = c.FieldID, c.Name, c
			ops = append(ops, o)
			newCols[c.Name] = true
			continue
		}
		col := func(k Kind) Op {
			o := mk(k)
			o.FieldID, o.Column, o.Col, o.OldCol = c.FieldID, c.Name, c, oc
			return o
		}
		if oc.Name != c.Name {
			o := col(RenameColumn)
			o.OldName, o.NewName = oc.Name, c.Name
			ops = append(ops, o)
		}
		if oc.PGType != c.PGType {
			o := col(AlterType)
			o.OldLogical, o.NewLogical = logical(in.CurApp, ct.ObjectID, c.FieldID), logical(in.TargetApp, tt.ObjectID, c.FieldID)
			ops = append(ops, o)
		} else if o, ok := narrow(in, ct.ObjectID, c.FieldID); ok {
			n := col(NarrowType)
			n.OldLogical, n.NewLogical, n.Allowed, n.MaxLength = o.OldLogical, o.NewLogical, o.Allowed, o.MaxLength
			ops = append(ops, n)
		}
		switch {
		case c.Default != nil && (oc.Default == nil || *oc.Default != *c.Default):
			ops = append(ops, col(SetDefault))
		case c.Default == nil && oc.Default != nil:
			ops = append(ops, col(DropDefault))
		}
		switch {
		case c.NotNull && !oc.NotNull:
			ops = append(ops, col(AddNotNull))
		case !c.NotNull && oc.NotNull:
			ops = append(ops, col(DropNotNull))
		}
		if msg := encryptionChange(in, ct.ObjectID, c.FieldID); msg != "" {
			o := col(Unsupported)
			o.Message = msg
			ops = append(ops, o)
		}
		if removed := removedEnum(in, ct.ObjectID, c.FieldID); len(removed) > 0 {
			o := col(RemoveEnumOptions)
			o.Removed = removed
			ops = append(ops, o)
		}
	}
	for _, oc := range ct.Columns {
		if tt.ColumnByField(oc.FieldID) == nil {
			if _, m2m := in.Target.M2M[oc.FieldID]; m2m {
				continue // ref → multiref：在中间表处报告不支持
			}
			o := mk(DropColumn)
			o.FieldID, o.Column, o.OldCol = oc.FieldID, oc.Name, oc
			o.Definition = fieldDefinition(in.CurApp, ct.ObjectID, oc.FieldID)
			ops = append(ops, o)
		}
	}
	for _, oi := range ct.Indexes {
		if ni := tt.Index(oi.ID); ni == nil || !sameIndex(oi, ni) {
			o := mk(DropIndex)
			o.Index = oi
			ops = append(ops, o)
		}
	}
	for _, ni := range tt.Indexes {
		if oi := ct.Index(ni.ID); oi == nil || !sameIndex(oi, ni) {
			k := CreateIndex
			if ni.Unique {
				k = CreateUniqueIndex
			}
			o := mk(k)
			o.Index = ni
			ops = append(ops, o)
		}
	}
	for _, of := range ct.ForeignKeys {
		if nf := tt.ForeignKey(of.ID); nf == nil || !sameFK(in, of, nf) {
			o := mk(DropForeignKey)
			o.FK, o.Column = of, of.Columns[0]
			ops = append(ops, o)
		}
	}
	for _, nf := range tt.ForeignKeys {
		if of := ct.ForeignKey(nf.ID); of == nil || !sameFK(in, of, nf) {
			o := mk(AddForeignKey)
			o.FK, o.Column, o.NewColumn = nf, nf.Columns[0], newCols[nf.Columns[0]]
			ops = append(ops, o)
		}
	}
	if tt.CalcRev > ct.CalcRev {
		o := mk(RecalcTable)
		o.CalcRev = tt.CalcRev
		ops = append(ops, o)
	}
	for _, np := range tt.Policies {
		var op *physical.Policy
		for _, p := range ct.Policies {
			if p.Name == np.Name {
				op = p
			}
		}
		if op == nil || !reflect.DeepEqual(op, np) {
			o := mk(AlterPolicy)
			o.Policy = np
			ops = append(ops, o)
		}
	}
	return ops
}

// sameFK 判断外键是否不变：引用表按对象稳定 ID 比较，被引用的表改名不算变化
// （PG 中外键按 OID 引用，改名后自动跟随，ADR-466）。
func sameFK(in Input, of, nf *physical.ForeignKey) bool {
	if reflect.DeepEqual(of, nf) {
		return true
	}
	if of.RefSchema != nf.RefSchema || of.RefTable == nf.RefTable {
		return false
	}
	a, b := *of, *nf
	a.RefTable, b.RefTable = "", ""
	if !reflect.DeepEqual(a, b) {
		return false
	}
	co, to := tableByName(in.Cur, of.RefTable), tableByName(in.Target, nf.RefTable)
	return co != nil && to != nil && co.ObjectID == to.ObjectID
}

// tableByName 返回模型中名为 name 的业务表。
func tableByName(m *physical.Model, name string) *physical.Table {
	for _, t := range m.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func sameIndex(a, b *physical.Index) bool {
	return a.Name == b.Name && reflect.DeepEqual(a.Columns, b.Columns) && a.Unique == b.Unique && a.Primary == b.Primary &&
		a.Where == b.Where && a.Method == b.Method && a.NullsNotDistinct == b.NullsNotDistinct
}

// field 返回 DSL 中对象 objectID 的字段 fieldID。
func field(app *dsl.App, objectID, fieldID string) *dsl.Schema {
	if app == nil {
		return nil
	}
	for _, o := range app.Objects {
		if o.Metadata.ID != objectID || o.Spec.Schema == nil {
			continue
		}
		for _, p := range o.Spec.Schema.Properties {
			if p.Schema.XID == fieldID {
				return p.Schema
			}
		}
	}
	return nil
}

func logical(app *dsl.App, objectID, fieldID string) dsl.LogicalType {
	if f := field(app, objectID, fieldID); f != nil {
		lt, _ := f.LogicalType()
		return lt
	}
	return ""
}

// removedEnum 返回枚举字段被删除的选项（类型仍为 enum / multienum 时）。
func removedEnum(in Input, objectID, fieldID string) []string {
	of, nf := field(in.CurApp, objectID, fieldID), field(in.TargetApp, objectID, fieldID)
	if of == nil || nf == nil {
		return nil
	}
	olt, _ := of.LogicalType()
	nlt, _ := nf.LogicalType()
	if olt != nlt || (olt != dsl.TypeEnum && olt != dsl.TypeMultienum) {
		return nil
	}
	keep := map[string]bool{}
	for _, v := range nf.EnumValues() {
		keep[v] = true
	}
	var out []string
	for _, v := range of.EnumValues() {
		if !keep[v] {
			out = append(out, v)
		}
	}
	return out
}

// policyOrdered 把 RLS 策略引用了另一张新表的新表（组成明细的策略引用父表，第 8.10 节）移到其余表之后，
// 使建表时被引用的表已经存在；明细最多两层，一次后移即可。
func policyOrdered(tables []*physical.Table, cur *physical.Model) []*physical.Table {
	isNew := func(t *physical.Table) bool { return cur == nil || cur.Tables[t.ObjectID] == nil }
	// 新表的表名（大应用：逐个策略扫描其中引用的表名，不再对每对表做子串查找）
	newNames := map[string]int{}
	for _, o := range tables {
		if isNew(o) {
			newNames[o.Name]++
		}
	}
	refsNew := func(t *physical.Table) bool {
		for _, p := range t.Policies {
			for u := p.Using; ; {
				i := strings.Index(u, `."`)
				if i < 0 {
					break
				}
				u = u[i+2:]
				j := strings.IndexByte(u, '"')
				if j < 0 {
					break
				}
				name := u[:j]
				if j+1 < len(u) && u[j+1] == ' ' {
					n := newNames[name]
					if isNew(t) && name == t.Name {
						n-- // 不算自己
					}
					if n > 0 {
						return true
					}
				}
			}
		}
		return false
	}
	var first, later []*physical.Table
	for _, t := range tables {
		if isNew(t) && refsNew(t) {
			later = append(later, t)
		} else {
			first = append(first, t)
		}
	}
	return append(first, later...)
}

func sortedTables(m map[string]*physical.Table) []*physical.Table {
	out := make([]*physical.Table, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ObjectID < out[j].ObjectID
	})
	return out
}

func sortedKeys(m map[string]*physical.Table) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// narrow 判断列类型不变的逻辑类型收窄：text → enum（预检全部值都是合法选项）、longtext → text（预检 maxLength）。
func narrow(in Input, objectID, fieldID string) (Op, bool) {
	of, nf := field(in.CurApp, objectID, fieldID), field(in.TargetApp, objectID, fieldID)
	if of == nil || nf == nil {
		return Op{}, false
	}
	olt, _ := of.LogicalType()
	nlt, _ := nf.LogicalType()
	o := Op{OldLogical: olt, NewLogical: nlt}
	switch {
	case olt != dsl.TypeEnum && nlt == dsl.TypeEnum && (olt == dsl.TypeText || olt == dsl.TypeLongtext):
		o.Allowed = nf.EnumValues()
		return o, true
	case olt == dsl.TypeLongtext && nlt == dsl.TypeText && nf.MaxLength != nil:
		o.MaxLength = *nf.MaxLength
		return o, true
	}
	return Op{}, false
}

// docValue 返回对象 objectID 的文档与其通用 JSON 值。
func docValue(app *dsl.App, objectID string) (*dsl.Document, map[string]any) {
	if app == nil {
		return nil, nil
	}
	for _, o := range app.Objects {
		if o.Metadata.ID == objectID {
			d := app.Doc(o)
			if d == nil {
				return nil, nil
			}
			v, _ := d.Value.(map[string]any)
			return d, v
		}
	}
	return nil, nil
}

// fieldDefinition 返回被删除字段的 DSL 片段 {"object","field","schema"}。
func fieldDefinition(app *dsl.App, objectID, fieldID string) json.RawMessage {
	_, v := docValue(app, objectID)
	if v == nil {
		return nil
	}
	meta, _ := v["metadata"].(map[string]any)
	spec, _ := v["spec"].(map[string]any)
	sch, _ := spec["schema"].(map[string]any)
	props, _ := sch["properties"].(map[string]any)
	for name, raw := range props {
		f, _ := raw.(map[string]any)
		if f["x-zeokeel-id"] == fieldID {
			b, _ := json.Marshal(map[string]any{"object": meta["name"], "field": name, "schema": f})
			return b
		}
	}
	return nil
}

// objectDefinition 返回被删除对象的原始 YAML {"source"}。
func objectDefinition(app *dsl.App, objectID string) json.RawMessage {
	d, _ := docValue(app, objectID)
	if d == nil {
		return nil
	}
	b, _ := json.Marshal(map[string]string{"source": d.Source})
	return b
}

// incoming 返回当前模型中仍保留的表上指向 ct 的外键（按表名、外键名排序）。
func incoming(in Input, ct *physical.Table) []IncomingFK {
	var out []IncomingFK
	for _, t := range sortedTables(in.Cur.Tables) {
		if t.ObjectID == ct.ObjectID || in.Target.Tables[t.ObjectID] == nil {
			continue
		}
		for _, fk := range t.ForeignKeys {
			if fk.RefTable == ct.Name && !strings.HasSuffix(fk.RefSchema, "_sys") {
				out = append(out, IncomingFK{Table: t, FK: fk})
			}
		}
	}
	return out
}
