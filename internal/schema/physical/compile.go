package physical

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/store"
)

// PolicyCompiler 生成对象的 RLS 策略谓词（第 8.10 节；注入边 schema → authz，第 3.3 节）。
// 参数只用内置类型，使 authz 实现它时不必 import schema。
type PolicyCompiler interface {
	// RowPolicyUsing 返回对象 objectName 的 RLS 策略 USING 表达式（不含 USING 关键字），
	// 形状见第 8.10 节：rol_admin ∨ 各角色读行谓词 ∨ 共享谓词 ∨ 本事务中由当前用户写入的行；
	// 会话变量 U、R、D 展开为完整表达式。content 是 dsl_version.content（规范化 JSON）。
	RowPolicyUsing(appKey string, content json.RawMessage, objectName string) (string, error)
}

// Options 是编译参数。
type Options struct {
	Key      string          // 应用 key
	Content  json.RawMessage // dsl_version.content，交给 PolicyCompiler
	Policies PolicyCompiler  // 必填
	// Prev 是当前物理模型（可选）：沿用各表的 CalcRev、各列的 Transition 与未过期的别名；
	// 改名时把旧名加入别名，计算字段新增或定义变化时 CalcRev + 1。
	Prev *Model
	// Now 是计算别名保留期的当前时间；零值时取 time.Now()。
	Now time.Time
	// Expr 编译汇总过滤（CEL）以翻译为 SQL（第 8.6 节）；nil 时使用一个新的 expr.Engine。
	Expr *expr.Engine
	// AliasDays 非 nil 时覆盖 retention.aliasDays（测试环境的测试策略为 0：改名后旧名立即失效，第 6.20.2 节）。
	AliasDays *int
}

// 系统列定义（第 4.7 节）。
var sysColumns = []struct {
	name, pgType string
	notNull      bool
	def          string
}{
	{"id", "uuid", true, "uuidv7()"},
	{"created_at", "timestamptz", true, ""},
	{"created_by", "uuid", true, ""},
	{"updated_at", "timestamptz", true, ""},
	{"updated_by", "uuid", true, ""},
	{"owner_id", "uuid", false, ""},
	{"row_version", "bigint", true, "1"},
	{"deleted_at", "timestamptz", false, ""},
	{"deleted_by", "uuid", false, ""},
	{"_calc_rev", "integer", true, "0"},
}

// UniqueWhere 是唯一索引的部分索引条件（第 6.3 节）。
const UniqueWhere = "deleted_at IS NULL"

// Compile 把已校验的 DSL 编译为物理模型（第 6.3 节编译规则）。
func Compile(app *dsl.App, opts Options) (*Model, error) {
	if opts.Policies == nil {
		return nil, errors.New("编译物理模型需要 PolicyCompiler")
	}
	names, err := store.AppNamesFor(opts.Key)
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	m := Empty(opts.Key)
	for _, o := range app.Objects {
		ext, err := externalOf(app, o)
		if err != nil {
			return nil, fmt.Errorf("对象 %s: %w", o.Metadata.Name, err)
		}
		if ext != nil {
			if err := checkToExternal(ext, opts.Prev); err != nil {
				return nil, err
			}
			m.External[o.Metadata.ID] = ext
			continue
		}
		t, m2m, err := compileObject(app, o, names)
		if err != nil {
			return nil, fmt.Errorf("对象 %s: %w", o.Metadata.Name, err)
		}
		using, err := opts.Policies.RowPolicyUsing(opts.Key, opts.Content, o.Metadata.Name)
		if err != nil {
			return nil, fmt.Errorf("对象 %s 的 RLS 策略: %w", o.Metadata.Name, err)
		}
		pn, err := naming.RLSPolicyName(o.Metadata.ID)
		if err != nil {
			return nil, err
		}
		t.Policies = []*Policy{{Name: pn, Command: "ALL", Roles: []string{names.RWRole}, Using: using, WithCheck: "true"}}
		aliasDays := app.Application.Spec.AliasDaysOrDefault()
		if opts.AliasDays != nil {
			aliasDays = *opts.AliasDays
		}
		carry(t, opts.Prev, now, aliasDays)
		if err := markAdopt(t, opts.Prev); err != nil {
			return nil, fmt.Errorf("对象 %s: %w", o.Metadata.Name, err)
		}
		m.Tables[o.Metadata.ID] = t
		for id, mt := range m2m {
			m.M2M[id] = mt
		}
	}
	eng := opts.Expr
	if eng == nil {
		eng = expr.NewEngine(expr.EngineOptions{})
	}
	for _, o := range app.Objects {
		fs, err := rollupFunctions(app, o, names, eng)
		if err != nil {
			return nil, fmt.Errorf("对象 %s: %w", o.Metadata.Name, err)
		}
		m.Functions = append(m.Functions, fs...)
	}
	sort.Slice(m.Functions, func(i, j int) bool { return m.Functions[i].Name < m.Functions[j].Name })
	return m, nil
}

// rollupFunctions 为对象的汇总字段生成汇总函数（第 7.7 节）。函数体只引用目标模型中的名字（表名、列名），
// 改名后定义随之变化，由迁移在 switch 中 CREATE OR REPLACE。
func rollupFunctions(app *dsl.App, o *dsl.Object, names store.AppNames, eng *expr.Engine) ([]*Function, error) {
	if o.Spec.Schema == nil {
		return nil, nil
	}
	var out []*Function
	for _, p := range o.Spec.Schema.Properties {
		ru := p.Schema.XRollup
		if ru == nil {
			continue
		}
		rel, ok := o.Spec.Relations[ru.Relation]
		if !ok {
			return nil, fmt.Errorf("字段 %s 的汇总引用了不存在的关系 %s", p.Name, ru.Relation)
		}
		child := app.Object(rel.Object)
		if child == nil {
			return nil, fmt.Errorf("字段 %s 的汇总引用了不存在的对象 %s", p.Name, rel.Object)
		}
		name, err := naming.RollupFunctionName(o.Metadata.ID, p.Schema.XID)
		if err != nil {
			return nil, err
		}
		agg := "count(*)"
		if ru.Aggregate != "count" {
			agg = ru.Aggregate + "(c." + ident(naming.ColumnName(ru.Field)) + ")"
		}
		if ru.Aggregate == "sum" {
			agg = "coalesce(" + agg + ", 0)" // count、sum 无子记录时为 0（第 5.5.6 节）；count(*) 本身不为 NULL
		}
		where := "c." + ident(naming.ColumnName(rel.Field)) + " = $1 AND c.\"deleted_at\" IS NULL"
		if ru.Filter != "" {
			f, err := rollupFilter(app, child, ru.Filter, names, eng)
			if err != nil {
				return nil, fmt.Errorf("字段 %s 的汇总过滤: %w", p.Name, err)
			}
			where += " AND (" + f + ")"
		}
		def := fmt.Sprintf("UPDATE %s SET %s = (SELECT %s FROM %s c WHERE %s) WHERE \"id\" = $1",
			qualified(names.Schema, naming.TableName(o.Metadata.Name)), ident(naming.ColumnName(p.Name)), agg,
			qualified(names.Schema, naming.TableName(child.Metadata.Name)), where)
		out = append(out, &Function{Name: name, Kind: FunctionRollup, Definition: def, ObjectID: o.Metadata.ID, FieldID: p.Schema.XID})
	}
	return out, nil
}

// rollupFilter 把汇总过滤（CEL，变量 child）翻译为内联字面量的 SQL 条件（第 8.6 节，表别名 c）。
func rollupFilter(app *dsl.App, child *dsl.Object, src string, names store.AppNames, eng *expr.Engine) (string, error) {
	rec := ExprRecord(child)
	loc, err := time.LoadLocation(app.Application.Spec.Timezone)
	if err != nil {
		loc = time.UTC
	}
	env, err := eng.Env(expr.RollupFilterDecls(rec), loc)
	if err != nil {
		return "", err
	}
	prog, err := env.Compile(src, expr.BoolResult)
	if err != nil {
		return "", err
	}
	frag, err := sqlgen.Translate(prog, sqlgen.Options{Mode: sqlgen.RollupFilter, Alias: "c", AppKey: names.SK, Inline: true,
		TimeZone: app.Application.Spec.Timezone, Columns: recordColumns(rec)})
	if err != nil {
		return "", err
	}
	return frag.SQL, nil
}

// ExprRecord 返回对象记录在 CEL 中的结构（系统列 + 有列的业务字段，类型为逻辑类型）。
func ExprRecord(o *dsl.Object) *expr.Record {
	rec := &expr.Record{Name: o.Metadata.Name, Fields: expr.SystemFields()}
	if o.Spec.Schema == nil {
		return rec
	}
	for _, p := range o.Spec.Schema.Properties {
		lt, _ := p.Schema.LogicalType()
		f := expr.Field{Name: p.Name, Type: string(lt)}
		if p.Schema.MaxLength != nil {
			f.MaxLength = *p.Schema.MaxLength
		}
		rec.Fields = append(rec.Fields, f)
	}
	return rec
}

// recordColumns 把记录字段映射为同名列（第 6.3 节：列名 = api_name）。
func recordColumns(rec *expr.Record) func(string) (sqlgen.Column, bool) {
	return func(name string) (sqlgen.Column, bool) {
		for _, f := range rec.Fields {
			if f.Name == name {
				return sqlgen.Column{Name: naming.ColumnName(name), Type: f.Type}, true
			}
		}
		return sqlgen.Column{}, false
	}
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func qualified(schema, name string) string { return ident(schema) + "." + ident(name) }

// carry 沿用当前模型中的 CalcRev、列的过渡状态与未过期的别名；改名时旧名成为别名（保留 aliasDays 天）；
// 已有表上新增计算字段或计算定义变化时 CalcRev + 1，这些列进入 backfilling（第 6.11.1 节）。
func carry(t *Table, prev *Model, now time.Time, aliasDays int) {
	if prev == nil {
		return
	}
	pt := prev.Tables[t.ObjectID]
	if pt == nil {
		return
	}
	until := now.Add(time.Duration(aliasDays) * 24 * time.Hour)
	t.Aliases = carryAliases(pt.Aliases, pt.Name, t.Name, now, until, aliasDays)
	t.CalcRev = pt.CalcRev
	bump := false
	for _, c := range t.Columns {
		pc := pt.ColumnByField(c.FieldID)
		if pc == nil {
			if c.CalcDef != "" {
				bump = true
				c.Transition = TransitionBackfilling
			}
			continue
		}
		if pc.Transition != "" {
			c.Transition = pc.Transition
		}
		c.Aliases = carryAliases(pc.Aliases, pc.Name, c.Name, now, until, aliasDays)
		if c.CalcDef != "" && c.CalcDef != pc.CalcDef {
			bump = true
			c.Transition = TransitionBackfilling
		}
	}
	if bump {
		t.CalcRev++
	}
}

// carryAliases 返回沿用后的别名：去掉已过期的与等于新名的；aliasDays 缩短时截止时间收紧到 until（为 0 时全部去掉）；
// 改名时追加旧名。
func carryAliases(prev []Alias, oldName, newName string, now, until time.Time, aliasDays int) []Alias {
	var out []Alias
	if aliasDays <= 0 {
		prev = nil
	}
	for _, a := range activeAliases(prev, now) {
		if a.Name != newName && a.Name != oldName {
			if a.Until.After(until) {
				a.Until = until
			}
			out = append(out, a)
		}
	}
	if oldName != newName && aliasDays > 0 {
		out = append(out, Alias{Name: oldName, Until: until})
	}
	return out
}

func compileObject(app *dsl.App, o *dsl.Object, names store.AppNames) (*Table, map[string]*Table, error) {
	oid := o.Metadata.ID
	t := &Table{ObjectID: oid, Name: naming.TableName(o.Metadata.Name), RLS: true,
		ForeignKeys: []*ForeignKey{}, Policies: []*Policy{}, Triggers: []*Trigger{}}
	for _, sc := range sysColumns {
		c := &Column{FieldID: naming.SysColumnFieldID(sc.name), Name: sc.name, PGType: sc.pgType, NotNull: sc.notNull, Transition: TransitionActive}
		if sc.def != "" {
			d := sc.def
			c.Default = &d
		}
		t.Columns = append(t.Columns, c)
	}
	pk, err := naming.PrimaryKeyName(oid)
	if err != nil {
		return nil, nil, err
	}
	t.Indexes = append(t.Indexes, &Index{ID: naming.AutoID(naming.AutoPK, oid), Name: pk, Columns: []string{"id"}, Unique: true, Primary: true, Method: "btree"})
	for _, si := range []struct {
		kind naming.AutoKind
		sys  naming.SysIndex
		col  string
	}{
		{naming.AutoSysOwner, naming.SysIndexOwner, "owner_id"},
		{naming.AutoSysUpdated, naming.SysIndexUpdated, "updated_at DESC"},
		{naming.AutoSysCreated, naming.SysIndexCreated, "created_at DESC"},
	} {
		n, err := naming.SysIndexName(oid, si.sys)
		if err != nil {
			return nil, nil, err
		}
		t.Indexes = append(t.Indexes, &Index{ID: naming.AutoID(si.kind, oid), Name: n, Columns: []string{si.col}, Method: "btree"})
	}

	m2m := map[string]*Table{}
	var props dsl.Properties
	if o.Spec.Schema != nil {
		props = o.Spec.Schema.Properties
	}
	for _, p := range props {
		f := p.Schema
		fid := f.XID
		lt, _ := f.LogicalType()
		col := naming.ColumnName(p.Name)
		switch lt {
		case dsl.TypeMultifile:
			continue // 关联存于 file_link
		case dsl.TypeMultiref:
			mt, err := compileM2M(app, o, p.Name, f, names)
			if err != nil {
				return nil, nil, err
			}
			m2m[fid] = mt
			continue
		}
		pg := f.PGType()
		if pg == "" {
			return nil, nil, fmt.Errorf("字段 %s 无法确定列类型", p.Name)
		}
		c := &Column{FieldID: fid, Name: col, PGType: pg, Transition: TransitionActive}
		if f.XDB != nil && f.XDB.NotNull != nil && *f.XDB.NotNull {
			c.NotNull = true
			if c.NotNullConstraint, err = naming.NotNullName(oid, fid); err != nil {
				return nil, nil, err
			}
		}
		if d, ok := DefaultLiteral(pg, f.Default); ok {
			c.Default = &d
		}
		c.CalcDef = calcDef(f)
		if f.XRollup != nil && (f.XRollup.Aggregate == "count" || f.XRollup.Aggregate == "sum") {
			d := "0"
			c.Default = &d
		}
		t.Columns = append(t.Columns, c)
		if f.IsEncrypted() {
			if err := addBlindIndex(t, oid, fid); err != nil {
				return nil, nil, err
			}
		}

		switch lt {
		case dsl.TypeRef:
			if f.XRef != nil && !f.XRef.CrossApp(names.Key) { // 跨应用引用：uuid 列，无 FK（第 6.3 节）
				target := app.Object(f.XRef.Object)
				if target == nil {
					return nil, nil, fmt.Errorf("字段 %s 引用的对象 %s 不存在", p.Name, f.XRef.Object)
				}
				if err := addFK(t, oid, fid, col, names.Schema, naming.TableName(target.Metadata.Name)); err != nil {
					return nil, nil, err
				}
			}
		case dsl.TypeFile:
			if err := addFK(t, oid, fid, col, names.SysSchema, "files"); err != nil {
				return nil, nil, err
			}
		case dsl.TypeMultiuser, dsl.TypeMultienum:
			n, err := naming.GINIndexName(oid, fid)
			if err != nil {
				return nil, nil, err
			}
			t.Indexes = append(t.Indexes, &Index{ID: naming.AutoID(naming.AutoGIN, fid), Name: n, Columns: []string{col}, Method: "gin"})
		case dsl.TypeAutonumber:
			n, err := naming.AutonumberIndexName(oid, fid)
			if err != nil {
				return nil, nil, err
			}
			t.Indexes = append(t.Indexes, &Index{ID: naming.AutoID(naming.AutoAutonumber, fid), Name: n, Columns: []string{col}, Unique: true, Where: UniqueWhere, Method: "btree"})
		}
	}
	for _, ix := range o.Spec.Indexes {
		n, err := naming.IndexName(oid, ix.ID, ix.Unique)
		if err != nil {
			return nil, nil, err
		}
		cols := make([]string, len(ix.Fields))
		for i, f := range ix.Fields {
			cols[i] = naming.ColumnName(f)
		}
		idx := &Index{ID: ix.ID, Name: n, Columns: cols, Unique: ix.Unique, Method: "btree"}
		if ix.Unique {
			idx.Where = UniqueWhere
			idx.NullsNotDistinct = ix.NullsNotDistinct
		}
		t.Indexes = append(t.Indexes, idx)
	}
	for _, ix := range t.Indexes {
		ix.Columns = withIDTiebreak(ix)
	}
	if err := checkUniqueNames(t); err != nil {
		return nil, nil, err
	}
	return t, m2m, nil
}

// withIDTiebreak 给非唯一、无条件的 btree 索引末尾追加 id（方向同最后一列，ADR-535）：查询编译器总是以 id 作为最后的排序键，
// 索引带上 id 后 "过滤 + 排序 + LIMIT" 可以直接按索引顺序读出前几行，不必把同值的整组行读出来再排序。
// 唯一索引（改变唯一性）、主键、GIN、部分索引（盲索引等等值查找）不追加；已含 id 的不重复追加。
func withIDTiebreak(ix *Index) []string {
	if ix.Unique || ix.Primary || ix.Method != "btree" || ix.Where != "" || len(ix.Columns) == 0 {
		return ix.Columns
	}
	for _, c := range ix.Columns {
		if c == "id" || strings.HasPrefix(c, "id ") {
			return ix.Columns
		}
	}
	id := "id"
	if strings.HasSuffix(ix.Columns[len(ix.Columns)-1], " DESC") {
		id = "id DESC"
	}
	return append(append(make([]string, 0, len(ix.Columns)+1), ix.Columns...), id)
}

// calcDef 返回计算字段定义的规范化文本（公式表达式或汇总的 JSON）；非计算字段为空。
func calcDef(f *dsl.Schema) string {
	switch {
	case f.XFormula != "":
		return "formula:" + f.XFormula
	case f.XRollup != nil:
		b, _ := json.Marshal(f.XRollup)
		return "rollup:" + string(b)
	}
	return ""
}

// addFK 添加外键与自动 FK 索引（第 6.3、6.4 节）。
func addFK(t *Table, oid, fid, col, refSchema, refTable string) error {
	fk, err := naming.ForeignKeyName(oid, fid)
	if err != nil {
		return err
	}
	ix, err := naming.FKIndexName(oid, fid)
	if err != nil {
		return err
	}
	id := naming.AutoID(naming.AutoFK, fid)
	t.ForeignKeys = append(t.ForeignKeys, &ForeignKey{ID: id, Name: fk, Columns: []string{col}, RefSchema: refSchema, RefTable: refTable,
		RefColumns: []string{"id"}, OnDelete: "RESTRICT"})
	t.Indexes = append(t.Indexes, &Index{ID: id, Name: ix, Columns: []string{col}, Method: "btree"})
	return nil
}

// compileM2M 生成 multiref 的中间表 m2m_<对象短码>_<字段短码>：(source_id, target_id)。
// 规格未给出中间表的约束命名，这里取 pk_<表名>、fk_<表名>_s / _t、ix_<表名>_t。
func compileM2M(app *dsl.App, o *dsl.Object, field string, f *dsl.Schema, names store.AppNames) (*Table, error) {
	name, err := naming.M2MTableName(o.Metadata.ID, f.XID)
	if err != nil {
		return nil, err
	}
	if f.XRef == nil {
		return nil, fmt.Errorf("multiref 字段 %s 缺少 x-zeokeel-ref", field)
	}
	target := app.Object(f.XRef.Object)
	if target == nil {
		return nil, fmt.Errorf("字段 %s 引用的对象 %s 不存在", field, f.XRef.Object)
	}
	t := &Table{ObjectID: o.Metadata.ID, Name: name, Policies: []*Policy{}, Triggers: []*Trigger{},
		Columns: []*Column{
			{FieldID: "m2m:source_id", Name: "source_id", PGType: "uuid", NotNull: true, Transition: TransitionActive},
			{FieldID: "m2m:target_id", Name: "target_id", PGType: "uuid", NotNull: true, Transition: TransitionActive},
		},
		Indexes: []*Index{
			{ID: "auto:pk:" + f.XID, Name: "pk_" + name, Columns: []string{"source_id", "target_id"}, Unique: true, Primary: true, Method: "btree"},
			{ID: "auto:m2m_target:" + f.XID, Name: "ix_" + name + "_t", Columns: []string{"target_id"}, Method: "btree"},
		},
		ForeignKeys: []*ForeignKey{
			{ID: "auto:m2m_source:" + f.XID, Name: "fk_" + name + "_s", Columns: []string{"source_id"}, RefSchema: names.Schema,
				RefTable: naming.TableName(o.Metadata.Name), RefColumns: []string{"id"}, OnDelete: "RESTRICT"},
			{ID: "auto:m2m_target:" + f.XID, Name: "fk_" + name + "_t", Columns: []string{"target_id"}, RefSchema: names.Schema,
				RefTable: naming.TableName(target.Metadata.Name), RefColumns: []string{"id"}, OnDelete: "RESTRICT"},
		},
	}
	return t, nil
}

// checkUniqueNames 断言同一表内派生对象名称唯一且不超过 63 字节（第 6.4 节：违反即为程序缺陷）。
func checkUniqueNames(t *Table) error {
	seen := map[string]bool{}
	for _, i := range t.Indexes {
		if seen[i.Name] || len(i.Name) > naming.MaxIdentifierBytes {
			return fmt.Errorf("程序缺陷：索引名 %s 重复或超长", i.Name)
		}
		seen[i.Name] = true
	}
	return nil
}

// DefaultLiteral 把 DSL default 转换为列的 DB DEFAULT（SQL 常量表达式）。
// 以 "$" 开头的运行时默认值（$me、$today、$now 等）不生成 DB DEFAULT（第 6.3 节），返回 ok = false。
// 非负数字与布尔值不带类型转换，其余常量写成 '<文本>'::<类型>。
func DefaultLiteral(pgType string, v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		if strings.HasPrefix(x, "$") {
			return "", false
		}
		return Quote(x) + "::" + pgType, true
	case bool:
		if x {
			return "true", true
		}
		return "false", true
	case json.Number:
		s := x.String()
		if strings.HasPrefix(s, "-") {
			return Quote(s) + "::" + pgType, true
		}
		return s, true
	case float64:
		return DefaultLiteral(pgType, json.Number(fmt.Sprint(x)))
	case int:
		return DefaultLiteral(pgType, json.Number(fmt.Sprint(x)))
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = arrayElem(fmt.Sprint(e))
		}
		return Quote("{"+strings.Join(parts, ",")+"}") + "::" + pgType, true
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(x); err != nil {
			return "", false
		}
		return Quote(strings.TrimSpace(buf.String())) + "::" + pgType, true
	}
}

// arrayElem 返回 PG 数组字面量中的元素：含特殊字符时加双引号。
func arrayElem(s string) string {
	if s == "" || strings.ContainsAny(s, `{},"\ `) || strings.EqualFold(s, "null") {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	return s
}

// Quote 返回 SQL 字符串字面量（单引号加倍）。
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// storageKey 把应用引用（"<key>" 或 "<key>@test"）换为存储键 <sk>（sqlgen 以它拼出 app_<sk>_sys）。
func storageKey(ref string) string {
	k, env := store.SplitAppRef(ref)
	return store.StorageKey(k, env)
}

// TranslateUsing 把有损类型变更的 USING 转换表达式（CEL，第 8.6 节 USING 列）翻译为 SQL：self 是迁移前的记录
// （cur 中字段所在对象的字段名与类型），列名取目标 DSL target 中同一稳定 ID 的字段名（USING 在 switch 中改名之后执行）；
// 字面量内联、不带表别名。eng 为 nil 时使用一个新的 expr.Engine。
func TranslateUsing(cur, target *dsl.App, key, fieldID, src string, eng *expr.Engine) (string, error) {
	var obj *dsl.Object
	for _, o := range cur.Objects {
		if o.Spec.Schema != nil && propByID(o.Spec.Schema.Properties, fieldID) != nil {
			obj = o
		}
	}
	if obj == nil {
		return "", fmt.Errorf("字段 %s 不在当前发布的 DSL 中", fieldID)
	}
	var tobj *dsl.Object
	for _, o := range target.Objects {
		if o.Metadata.ID == obj.Metadata.ID {
			tobj = o
		}
	}
	if tobj == nil || tobj.Spec.Schema == nil {
		return "", fmt.Errorf("字段 %s 所在的对象已删除", fieldID)
	}
	if eng == nil {
		eng = expr.NewEngine(expr.EngineOptions{})
	}
	rec := ExprRecord(obj)
	loc, err := time.LoadLocation(cur.Application.Spec.Timezone)
	if err != nil {
		loc = time.UTC
	}
	env, err := eng.Env(expr.FormulaDecls(rec), loc)
	if err != nil {
		return "", err
	}
	prog, err := env.Compile(src, expr.AnyResult)
	if err != nil {
		return "", err
	}
	names := map[string]string{}
	for _, p := range obj.Spec.Schema.Properties {
		if tp := propByID(tobj.Spec.Schema.Properties, p.Schema.XID); tp != nil {
			names[p.Name] = naming.ColumnName(tp.Name)
		}
	}
	for _, f := range expr.SystemFields() {
		names[f.Name] = f.Name
	}
	frag, err := sqlgen.Translate(prog, sqlgen.Options{Mode: sqlgen.Using, AppKey: storageKey(key), Inline: true, TimeZone: cur.Application.Spec.Timezone,
		Columns: func(name string) (sqlgen.Column, bool) {
			c, ok := recordColumns(rec)(name)
			if ok {
				c.Name, ok = names[name]
			}
			return c, ok
		}})
	if err != nil {
		return "", err
	}
	return frag.SQL, nil
}

func propByID(ps dsl.Properties, id string) *dsl.Property {
	for i := range ps {
		if ps[i].Schema.XID == id {
			return &ps[i]
		}
	}
	return nil
}
