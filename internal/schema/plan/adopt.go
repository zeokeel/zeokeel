package plan

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 迁入外部对象（第 10.9.6 节第 3 步）：新表照常建立，随后在同一步骤中从来源表复制数据；
// 来源表保持不变（业务切换后由 DBA 删除）。系统列：id 取来源主键，created_at / updated_at 取迁入时间，
// created_by / updated_by 取系统用户，owner_id 为空，其余取列默认值。

// adoptSource 返回来源表的限定名。
func adoptSource(src *physical.ExternalTable) string { return ddl.Qualified(src.Schema, src.Table) }

// adoptColumns 返回新表中需要从来源表复制的业务列（系统列除外）。
func adoptColumns(t *physical.Table) []*physical.Column {
	var out []*physical.Column
	for _, c := range t.Columns {
		if !strings.HasPrefix(c.FieldID, "sys:") {
			out = append(out, c)
		}
	}
	return out
}

// adoptCopy 返回复制数据的语句（以应用 owner 执行；owner 需要来源表的 SELECT 权限）。
func (b *builder) adoptCopy(t *physical.Table) string {
	sys := physical.Quote(contract.SystemUserID.String()) + "::uuid"
	cols := []string{`"id"`, `"created_at"`, `"created_by"`, `"updated_at"`, `"updated_by"`}
	vals := []string{"s." + ddl.Ident(t.AdoptFrom.Key), "now()", sys, "now()", sys}
	for _, c := range adoptColumns(t) {
		cols = append(cols, ddl.Ident(c.Name))
		vals = append(vals, "s."+ddl.Ident(c.Name)+"::"+c.PGType)
	}
	return fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s s", b.qual(t.Name), strings.Join(cols, ", "),
		strings.Join(vals, ", "), adoptSource(t.AdoptFrom))
}

// adoptCheck 添加预检：来源表存在、应用 owner 有其 SELECT 权限、主键列为 uuid、新表的每个业务列在来源表中都有同名列。
// 查询返回缺失项。预检以 migrator 执行，它没有来源 schema 的 USAGE，因此只查系统目录（不用 to_regclass）。
func (b *builder) adoptCheck(i int, t *physical.Table) {
	src := t.AdoptFrom
	rel := fmt.Sprintf("(SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = %s AND c.relname = %s)",
		physical.Quote(src.Schema), physical.Quote(src.Table))
	names := []string{physical.Quote(src.Key)}
	for _, c := range adoptColumns(t) {
		names = append(names, physical.Quote(c.Name))
	}
	q := fmt.Sprintf("SELECT x.col FROM unnest(ARRAY[%s]::text[]) AS x(col) WHERE NOT EXISTS (SELECT 1 FROM pg_attribute a "+
		"WHERE a.attrelid = %s AND a.attname = x.col AND a.attnum > 0 AND NOT a.attisdropped) "+
		"UNION ALL SELECT a.attname::text || ' 不是 uuid' FROM pg_attribute a WHERE a.attrelid = %s AND a.attname = %s AND a.atttypid <> 'uuid'::regtype "+
		"UNION ALL SELECT '无 SELECT 权限' FROM pg_class c WHERE c.oid = %s AND NOT has_table_privilege(%s, c.oid, 'SELECT')",
		strings.Join(names, ", "), rel, rel, physical.Quote(src.Key), rel, physical.Quote(b.g.Names.OwnerRole))
	b.add(i, PhasePreflight, Step{Kind: StepCheckValues, Table: t.Name, Statements: []string{q}, DoneCheck: DoneCheck{Type: CheckQuery},
		Message: fmt.Sprintf("迁入来源表 %s.%s 不存在、缺少列、主键不是 uuid，或应用 owner 角色没有其 SELECT 权限", src.Schema, src.Table)})
}
