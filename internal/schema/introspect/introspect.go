// Package introspect 读取 pg_catalog 中应用业务 schema 的实际结构，并与物理模型比较
// （规格第 6.2 节；用于漂移检测第 6.14 节、预演与往返测试第 17.2 节）。
package introspect

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Read 读取 app_<key> 中全部表的结构。返回的模型以表名为键（目录中没有稳定 ID），
// 列、索引、外键、策略的 ID 字段为空；系统列与业务列的 NotNullConstraint 均为实际约束名。
func Read(ctx context.Context, q store.DBTX, key string) (*physical.Model, error) {
	names, err := store.AppNamesFor(key)
	if err != nil {
		return nil, err
	}
	return ReadSchemas(ctx, q, key, names.Schema, names.SysSchema)
}

// ReadSchemas 同 Read，但读取指定的业务 schema 与系统 schema（迁移预演的临时 schema，第 6.6.5 节）。
func ReadSchemas(ctx context.Context, q store.DBTX, key, schema, sys string) (*physical.Model, error) {
	names := store.AppNames{Key: key, Schema: schema, SysSchema: sys}
	m := physical.Empty(key)
	byOID := map[uint32]*physical.Table{}
	rows, err := q.Query(ctx, `SELECT c.oid, c.relname, c.relrowsecurity AND c.relforcerowsecurity
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') ORDER BY c.relname`, names.Schema)
	if err != nil {
		return nil, fmt.Errorf("读取表: %w", err)
	}
	var oids []uint32
	for rows.Next() {
		var oid uint32
		t := &physical.Table{Columns: []*physical.Column{}, Indexes: []*physical.Index{}, ForeignKeys: []*physical.ForeignKey{},
			Policies: []*physical.Policy{}, Triggers: []*physical.Trigger{}}
		if err := rows.Scan(&oid, &t.Name, &t.RLS); err != nil {
			rows.Close()
			return nil, err
		}
		byOID[oid] = t
		oids = append(oids, oid)
		m.Tables[t.Name] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := readFunctions(ctx, q, names.SysSchema, m); err != nil {
		return nil, err
	}
	if len(oids) == 0 {
		return m, nil
	}
	steps := []func() error{
		func() error { return readColumns(ctx, q, oids, byOID) },
		func() error { return readIndexes(ctx, q, oids, byOID) },
		func() error { return readForeignKeys(ctx, q, oids, byOID) },
		func() error { return readPolicies(ctx, q, oids, byOID) },
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// readFunctions 读取 app_<key>_sys 中的汇总函数（rollup_ 前缀）及其函数体。
func readFunctions(ctx context.Context, q store.DBTX, sys string, m *physical.Model) error {
	rows, err := q.Query(ctx, `SELECT p.proname, p.prosrc FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname = $1 AND p.proname LIKE 'rollup\_%' ORDER BY p.proname`, sys)
	if err != nil {
		return fmt.Errorf("读取函数: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		f := &physical.Function{Kind: physical.FunctionRollup}
		if err := rows.Scan(&f.Name, &f.Definition); err != nil {
			return err
		}
		m.Functions = append(m.Functions, f)
	}
	return rows.Err()
}

func readColumns(ctx context.Context, q store.DBTX, oids []uint32, byOID map[uint32]*physical.Table) error {
	rows, err := q.Query(ctx, `SELECT a.attrelid, a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
       pg_get_expr(d.adbin, d.adrelid),
       (SELECT con.conname FROM pg_constraint con
         WHERE con.conrelid = a.attrelid AND con.contype = 'n' AND con.conkey = ARRAY[a.attnum] LIMIT 1)
  FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
 WHERE a.attrelid = ANY ($1) AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attrelid, a.attnum`, oids)
	if err != nil {
		return fmt.Errorf("读取列: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var nn *string
		c := &physical.Column{Transition: physical.TransitionActive}
		if err := rows.Scan(&oid, &c.Name, &c.PGType, &c.NotNull, &c.Default, &nn); err != nil {
			return err
		}
		c.PGType = NormalizeType(c.PGType)
		if nn != nil {
			c.NotNullConstraint = *nn
		}
		byOID[oid].Columns = append(byOID[oid].Columns, c)
	}
	return rows.Err()
}

// readIndexes 读取索引。普通列取 attname（pg_get_indexdef 会给保留字列名加引号，如 "order"，与模型比较时误报漂移）；
// 表达式列取 pg_get_indexdef。
func readIndexes(ctx context.Context, q store.DBTX, oids []uint32, byOID map[uint32]*physical.Table) error {
	rows, err := q.Query(ctx, `SELECT i.indrelid, ic.relname, i.indisunique, i.indisprimary, i.indnullsnotdistinct, am.amname,
       coalesce(pg_get_expr(i.indpred, i.indrelid), ''),
       ARRAY(SELECT CASE WHEN i.indkey[k] <> 0
                         THEN (SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attnum = i.indkey[k])
                         ELSE pg_get_indexdef(i.indexrelid, k + 1, true) END ||
                    CASE WHEN (i.indoption[k] & 1) = 1 THEN ' DESC' ELSE '' END
               FROM generate_series(0, i.indnkeyatts - 1) AS k ORDER BY k)
  FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
 WHERE i.indrelid = ANY ($1) ORDER BY i.indrelid, ic.relname`, oids)
	if err != nil {
		return fmt.Errorf("读取索引: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		ix := &physical.Index{}
		if err := rows.Scan(&oid, &ix.Name, &ix.Unique, &ix.Primary, &ix.NullsNotDistinct, &ix.Method, &ix.Where, &ix.Columns); err != nil {
			return err
		}
		byOID[oid].Indexes = append(byOID[oid].Indexes, ix)
	}
	return rows.Err()
}

// bounded: 只读常量表，初始化后不再写入。
var delAction = map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}

func readForeignKeys(ctx context.Context, q store.DBTX, oids []uint32, byOID map[uint32]*physical.Table) error {
	rows, err := q.Query(ctx, `SELECT con.conrelid, con.conname,
       ARRAY(SELECT a.attname FROM unnest(con.conkey) WITH ORDINALITY AS k(n, o)
               JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.o),
       rn.nspname, rc.relname,
       ARRAY(SELECT a.attname FROM unnest(con.confkey) WITH ORDINALITY AS k(n, o)
               JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.n ORDER BY k.o),
       con.confdeltype::text
  FROM pg_constraint con JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
 WHERE con.contype = 'f' AND con.conrelid = ANY ($1) ORDER BY con.conrelid, con.conname`, oids)
	if err != nil {
		return fmt.Errorf("读取外键: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var del string
		fk := &physical.ForeignKey{}
		if err := rows.Scan(&oid, &fk.Name, &fk.Columns, &fk.RefSchema, &fk.RefTable, &fk.RefColumns, &del); err != nil {
			return err
		}
		fk.OnDelete = delAction[del]
		byOID[oid].ForeignKeys = append(byOID[oid].ForeignKeys, fk)
	}
	return rows.Err()
}

// bounded: 只读常量表，初始化后不再写入。
var polCmd = map[string]string{"*": "ALL", "r": "SELECT", "a": "INSERT", "w": "UPDATE", "d": "DELETE"}

func readPolicies(ctx context.Context, q store.DBTX, oids []uint32, byOID map[uint32]*physical.Table) error {
	rows, err := q.Query(ctx, `SELECT p.polrelid, p.polname, p.polcmd::text,
       ARRAY(SELECT CASE WHEN r.oid = 0 THEN 'public' ELSE pg_get_userbyid(r.oid)::text END
               FROM unnest(p.polroles) AS r(oid) ORDER BY 1),
       coalesce(pg_get_expr(p.polqual, p.polrelid), ''), coalesce(pg_get_expr(p.polwithcheck, p.polrelid), '')
  FROM pg_policy p WHERE p.polrelid = ANY ($1) AND p.polpermissive ORDER BY p.polrelid, p.polname`, oids)
	if err != nil {
		return fmt.Errorf("读取策略: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var cmd string
		p := &physical.Policy{}
		if err := rows.Scan(&oid, &p.Name, &cmd, &p.Roles, &p.Using, &p.WithCheck); err != nil {
			return err
		}
		p.Command = polCmd[cmd]
		byOID[oid].Policies = append(byOID[oid].Policies, p)
	}
	return rows.Err()
}

// IndexState 返回 schema 中索引是否存在、是否有效（CIC 的完成条件，第 6.8.2 节）。
func IndexState(ctx context.Context, q store.DBTX, schema, name string) (exists, valid bool, err error) {
	err = q.QueryRow(ctx, `SELECT count(*) > 0, coalesce(bool_and(i.indisvalid), false)
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_index i ON i.indexrelid = c.oid
 WHERE n.nspname = $1 AND c.relname = $2`, schema, name).Scan(&exists, &valid)
	if err != nil {
		return false, false, fmt.Errorf("读取索引 %s 状态: %w", name, err)
	}
	return exists, valid, nil
}

// ConstraintState 返回表上的约束是否存在、是否已校验（VALIDATE 的完成条件）。
func ConstraintState(ctx context.Context, q store.DBTX, schema, table, name string) (exists, validated bool, err error) {
	err = q.QueryRow(ctx, `SELECT count(*) > 0, coalesce(bool_and(con.convalidated), false)
  FROM pg_constraint con JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relname = $2 AND con.conname = $3`, schema, table, name).Scan(&exists, &validated)
	if err != nil {
		return false, false, fmt.Errorf("读取约束 %s 状态: %w", name, err)
	}
	return exists, validated, nil
}

// bounded: 只读常量表，初始化后不再写入。
var typeAlias = map[string]string{
	"timestamp with time zone":    "timestamptz",
	"timestamp without time zone": "timestamp",
	"time without time zone":      "time",
	"character varying":           "varchar",
}

// NormalizeType 把 format_type 的结果规范化为物理模型中的写法。
func NormalizeType(t string) string {
	base, arr := strings.CutSuffix(t, "[]")
	if a, ok := typeAlias[base]; ok {
		base = a
	}
	if arr {
		return base + "[]"
	}
	return base
}

var (
	castRe  = regexp.MustCompile(`::[a-z_]+( [a-z]+)*(\[\])?`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// NormalizeExpr 规范化 SQL 表达式以便比较 pg_get_expr 的反解析结果与生成的文本：
// 小写、去掉类型转换、括号、引号与空白。这是启发式比较（足以区分常量与谓词的变化），不是语义等价判断。
func NormalizeExpr(s string) string {
	s = strings.ToLower(s)
	s = castRe.ReplaceAllString(s, "")
	s = strings.NewReplacer("(", "", ")", "", "'", "", `"`, "").Replace(s)
	return spaceRe.ReplaceAllString(s, "")
}

// Difference 是实际结构与模型之间的一处差异。
type Difference struct {
	Kind   string `json:"kind"`   // missing | different | extra
	Object string `json:"object"` // 表 | 列 | 索引 | 外键 | 策略 | RLS
	Name   string `json:"name"`   // <表>.<名称>
	Detail string `json:"detail,omitempty"`
	// Blocking 为 true 时阻止迁移（第 6.14 节）。
	Blocking bool `json:"blocking"`
}

// String 返回中文描述。
func (d Difference) String() string {
	switch d.Kind {
	case "missing":
		return "缺少" + d.Object + " " + d.Name
	case "extra":
		return "多出" + d.Object + " " + d.Name
	}
	s := d.Object + " " + d.Name + " 定义不同"
	if d.Detail != "" {
		s += "：" + d.Detail
	}
	return s
}

// Differences 是差异列表。
type Differences []Difference

// String 每行一条。
func (ds Differences) String() string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.String()
	}
	return strings.Join(out, "\n")
}

// Blocking 报告是否有阻止迁移的差异。
func (ds Differences) Blocking() bool {
	for _, d := range ds {
		if d.Blocking {
			return true
		}
	}
	return false
}

// TrashColumnPrefix 是回收站中列的名称前缀（第 6.4 节）：由回收站登记管理，比较时忽略。
const TrashColumnPrefix = "_trash_"

var managedPrefixes = []string{"pk_", "ix_", "ux_", "gx_"}

// Compare 比较模型 expected 与实际结构 actual（Read 的结果），按表名与对象名匹配（第 6.14 节）：
// 托管对象缺失或定义不同为阻止；多出的表、列、非托管前缀的索引只报告。
// 列顺序不比较（ADD COLUMN 总是追加在末尾）。策略谓词用 NormalizeExpr 启发式比较。
func Compare(expected, actual *physical.Model) []Difference {
	var ds []Difference
	add := func(kind, obj, name, detail string, blocking bool) {
		ds = append(ds, Difference{Kind: kind, Object: obj, Name: name, Detail: detail, Blocking: blocking})
	}
	want := map[string]*physical.Table{}
	for _, t := range expected.Tables {
		want[t.Name] = t
	}
	for _, t := range expected.M2M {
		want[t.Name] = t
	}
	actualByName := map[string]*physical.Table{}
	for _, t := range actual.Tables {
		actualByName[t.Name] = t
	}
	for _, name := range sortedNames(want) {
		et, at := want[name], actualByName[name]
		if at == nil {
			add("missing", "表", name, "", true)
			continue
		}
		if et.RLS && !at.RLS {
			add("different", "RLS", name, "未启用或未强制行级安全", true)
		}
		compareColumns(et, at, add)
		compareIndexes(et, at, add)
		compareFKs(et, at, add)
		comparePolicies(et, at, add)
	}
	for _, name := range sortedNames(actualByName) {
		if want[name] == nil {
			add("extra", "表", name, "", false)
		}
	}
	compareFunctions(expected, actual, add)
	return ds
}

// compareFunctions 比较 app_<key>_sys 中的汇总函数（按名称；函数体忽略首尾空白后逐字比较，PG 原样保存 SQL 函数体）。
func compareFunctions(expected, actual *physical.Model, add adder) {
	act := map[string]*physical.Function{}
	for _, f := range actual.Functions {
		act[f.Name] = f
	}
	want := map[string]bool{}
	for _, f := range expected.Functions {
		want[f.Name] = true
		a := act[f.Name]
		switch {
		case a == nil:
			add("missing", "函数", f.Name, "", true)
		case strings.TrimSpace(a.Definition) != strings.TrimSpace(f.Definition):
			add("different", "函数", f.Name, "函数体不同", true)
		}
	}
	for _, f := range actual.Functions {
		if !want[f.Name] {
			add("extra", "函数", f.Name, "", false)
		}
	}
}

type adder func(kind, obj, name, detail string, blocking bool)

func compareColumns(et, at *physical.Table, add adder) {
	for _, ec := range et.Columns {
		ac := at.Column(ec.Name)
		full := et.Name + "." + ec.Name
		if ac == nil {
			add("missing", "列", full, "", true)
			continue
		}
		var diffs []string
		if ec.PGType != ac.PGType {
			diffs = append(diffs, fmt.Sprintf("类型 %s ≠ %s", ec.PGType, ac.PGType))
		}
		if ec.NotNull != ac.NotNull {
			diffs = append(diffs, fmt.Sprintf("NOT NULL %v ≠ %v", ec.NotNull, ac.NotNull))
		}
		if ec.NotNullConstraint != "" && ec.NotNullConstraint != ac.NotNullConstraint {
			diffs = append(diffs, fmt.Sprintf("约束名 %s ≠ %s", ec.NotNullConstraint, ac.NotNullConstraint))
		}
		if normDefault(ec.Default) != normDefault(ac.Default) {
			diffs = append(diffs, fmt.Sprintf("默认值 %s ≠ %s", str(ec.Default), str(ac.Default)))
		}
		if len(diffs) > 0 {
			add("different", "列", full, strings.Join(diffs, "；"), true)
		}
	}
	for _, ac := range at.Columns {
		if et.Column(ac.Name) == nil && !strings.HasPrefix(ac.Name, TrashColumnPrefix) {
			add("extra", "列", et.Name+"."+ac.Name, "", false)
		}
	}
}

func compareIndexes(et, at *physical.Table, add adder) {
	find := func(t *physical.Table, name string) *physical.Index {
		for _, i := range t.Indexes {
			if i.Name == name {
				return i
			}
		}
		return nil
	}
	for _, ei := range et.Indexes {
		ai := find(at, ei.Name)
		full := et.Name + "." + ei.Name
		if ai == nil {
			add("missing", "索引", full, "", true)
			continue
		}
		if strings.Join(ei.Columns, ",") != strings.Join(ai.Columns, ",") || ei.Unique != ai.Unique || ei.Primary != ai.Primary ||
			ei.Method != ai.Method || NormalizeExpr(ei.Where) != NormalizeExpr(ai.Where) || ei.NullsNotDistinct != ai.NullsNotDistinct {
			add("different", "索引", full, fmt.Sprintf("期望 %v unique=%v nullsNotDistinct=%v where=%q，实际 %v unique=%v nullsNotDistinct=%v where=%q",
				ei.Columns, ei.Unique, ei.NullsNotDistinct, ei.Where, ai.Columns, ai.Unique, ai.NullsNotDistinct, ai.Where), true)
		}
	}
	for _, ai := range at.Indexes {
		if find(et, ai.Name) == nil {
			add("extra", "索引", et.Name+"."+ai.Name, "", managed(ai.Name))
		}
	}
}

func managed(name string) bool {
	for _, p := range managedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func compareFKs(et, at *physical.Table, add adder) {
	find := func(t *physical.Table, name string) *physical.ForeignKey {
		for _, f := range t.ForeignKeys {
			if f.Name == name {
				return f
			}
		}
		return nil
	}
	sig := func(f *physical.ForeignKey) string {
		return fmt.Sprintf("%v→%s.%s%v %s", f.Columns, f.RefSchema, f.RefTable, f.RefColumns, f.OnDelete)
	}
	for _, ef := range et.ForeignKeys {
		af := find(at, ef.Name)
		full := et.Name + "." + ef.Name
		if af == nil {
			add("missing", "外键", full, "", true)
		} else if sig(ef) != sig(af) {
			add("different", "外键", full, sig(ef)+" ≠ "+sig(af), true)
		}
	}
	for _, af := range at.ForeignKeys {
		if find(et, af.Name) == nil {
			add("extra", "外键", et.Name+"."+af.Name, "", true)
		}
	}
}

func comparePolicies(et, at *physical.Table, add adder) {
	find := func(t *physical.Table, name string) *physical.Policy {
		for _, p := range t.Policies {
			if p.Name == name {
				return p
			}
		}
		return nil
	}
	for _, ep := range et.Policies {
		ap := find(at, ep.Name)
		full := et.Name + "." + ep.Name
		if ap == nil {
			add("missing", "策略", full, "", true)
			continue
		}
		roles := append([]string(nil), ep.Roles...)
		sort.Strings(roles)
		if ep.Command != ap.Command || strings.Join(roles, ",") != strings.Join(ap.Roles, ",") ||
			NormalizeExpr(ep.Using) != NormalizeExpr(ap.Using) || NormalizeExpr(ep.WithCheck) != NormalizeExpr(ap.WithCheck) {
			add("different", "策略", full, fmt.Sprintf("USING 期望 %q，实际 %q", ep.Using, ap.Using), true)
		}
	}
	for _, ap := range at.Policies {
		if find(et, ap.Name) == nil {
			add("extra", "策略", et.Name+"."+ap.Name, "", true)
		}
	}
}

func normDefault(d *string) string {
	if d == nil {
		return ""
	}
	return NormalizeExpr(*d)
}

func str(d *string) string {
	if d == nil {
		return "（无）"
	}
	return *d
}

func sortedNames(m map[string]*physical.Table) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
