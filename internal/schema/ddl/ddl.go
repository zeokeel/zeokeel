// Package ddl 生成迁移 SQL（规格第 6.2 节：唯一允许拼接标识符的地方）。
// 标识符一律经 pgx.Identifier 引用；表达式（默认值、策略谓词、USING）来自物理模型，
// 由 DSL 编译器与 PolicyCompiler 生成，不含调用方输入。
package ddl

import (
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Gen 为一个应用生成 SQL。
type Gen struct {
	Names store.AppNames
}

// New 返回应用 key 的生成器。
func New(key string) (*Gen, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return nil, err
	}
	return &Gen{Names: n}, nil
}

// Ident 引用一个标识符。
func Ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// Qualified 返回 "schema"."name"。
func Qualified(schema, name string) string { return pgx.Identifier{schema, name}.Sanitize() }

func (g *Gen) tbl(name string) string { return Qualified(g.Names.Schema, name) }

func (g *Gen) alter(t *physical.Table) string { return "ALTER TABLE " + g.tbl(t.Name) + " " }

// columnDef 返回列定义（CREATE TABLE 与 ADD COLUMN 共用）。
func columnDef(c *physical.Column) string {
	var b strings.Builder
	b.WriteString(Ident(c.Name) + " " + c.PGType)
	if c.NotNull {
		if c.NotNullConstraint != "" {
			b.WriteString(" CONSTRAINT " + Ident(c.NotNullConstraint))
		}
		b.WriteString(" NOT NULL")
	}
	if c.Default != nil {
		b.WriteString(" DEFAULT " + *c.Default)
	}
	return b.String()
}

func indexCols(cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		if name, ok := strings.CutSuffix(c, " DESC"); ok {
			out[i] = Ident(name) + " DESC"
		} else {
			out[i] = Ident(c)
		}
	}
	return "(" + strings.Join(out, ", ") + ")"
}

func identList(cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = Ident(c)
	}
	return "(" + strings.Join(out, ", ") + ")"
}

// CreateTable 返回新建对象的全部语句：CreateTableBase 加上 RLS 策略（外键除外）。
// 迁移计划不用它：策略引用的表名与列名在 switch 改名之后才存在，策略由计划在 switch 中创建（第 6.6.2 节，ADR-466）。
func (g *Gen) CreateTable(t *physical.Table) []string {
	out := g.CreateTableBase(t)
	for _, p := range t.Policies {
		out = append(out, g.CreatePolicy(t, p))
	}
	return out
}

// CreateTableBase 返回新建对象在 expand 中的语句（第 6.6.2 节 "新建对象"）：
// 建表（含主键）、系统默认索引与其他索引（空表，不用 CONCURRENTLY）、ENABLE / FORCE ROW LEVEL SECURITY；
// 不含 RLS 策略与外键（外键由 AddForeignKey 在全部新表建好后添加）。
func (g *Gen) CreateTableBase(t *physical.Table) []string {
	var lines []string
	for _, c := range t.Columns {
		lines = append(lines, "  "+columnDef(c))
	}
	for _, i := range t.Indexes {
		if i.Primary {
			lines = append(lines, "  CONSTRAINT "+Ident(i.Name)+" PRIMARY KEY "+identList(i.Columns))
		}
	}
	out := []string{"CREATE TABLE " + g.tbl(t.Name) + " (\n" + strings.Join(lines, ",\n") + "\n)"}
	for _, i := range t.Indexes {
		if !i.Primary {
			out = append(out, g.CreateIndex(t, i, false))
		}
	}
	if t.RLS {
		out = append(out, g.alter(t)+"ENABLE ROW LEVEL SECURITY", g.alter(t)+"FORCE ROW LEVEL SECURITY")
	}
	return out
}

// DropPolicy 返回 DROP POLICY IF EXISTS（改类型前删除引用该列的策略，ADR-466）。
func (g *Gen) DropPolicy(table, name string) string {
	return "DROP POLICY IF EXISTS " + Ident(name) + " ON " + g.tbl(table)
}

// CreatePolicy 返回 CREATE POLICY（第 8.10 节形状）。
func (g *Gen) CreatePolicy(t *physical.Table, p *physical.Policy) string {
	return "CREATE POLICY " + Ident(p.Name) + " ON " + g.tbl(t.Name) + " AS PERMISSIVE FOR " + p.Command + " TO " + roles(p.Roles) +
		"\n  USING (" + p.Using + ")\n  WITH CHECK (" + p.WithCheck + ")"
}

// AlterPolicy 返回 ALTER POLICY（RLS 策略变更，switch）。
func (g *Gen) AlterPolicy(t *physical.Table, p *physical.Policy) string {
	return "ALTER POLICY " + Ident(p.Name) + " ON " + g.tbl(t.Name) + " TO " + roles(p.Roles) +
		" USING (" + p.Using + ") WITH CHECK (" + p.WithCheck + ")"
}

func roles(rs []string) string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = Ident(r)
	}
	return strings.Join(out, ", ")
}

// AddForeignKey 返回 ADD CONSTRAINT … FOREIGN KEY（新表上直接校验）。
func (g *Gen) AddForeignKey(t *physical.Table, fk *physical.ForeignKey) string {
	return g.alter(t) + "ADD CONSTRAINT " + Ident(fk.Name) + " FOREIGN KEY " + identList(fk.Columns) +
		" REFERENCES " + Qualified(fk.RefSchema, fk.RefTable) + " " + identList(fk.RefColumns) + " ON DELETE " + fk.OnDelete
}

// AddForeignKeyNotValid 返回 NOT VALID 的外键（已有列新增 FK 的 expand 步骤，第 6.6.2 节）。
func (g *Gen) AddForeignKeyNotValid(t *physical.Table, fk *physical.ForeignKey) string {
	return g.AddForeignKey(t, fk) + " NOT VALID"
}

// DropForeignKey 删除外键。
func (g *Gen) DropForeignKey(t *physical.Table, name string) string { return g.DropConstraint(t, name) }

// AddColumn 返回 ADD COLUMN（可带非 volatile 常量默认值与命名 NOT NULL 约束，第 6.6.2 节）。
func (g *Gen) AddColumn(t *physical.Table, c *physical.Column) string {
	return g.alter(t) + "ADD COLUMN " + columnDef(c)
}

// CreateIndex 返回 CREATE [UNIQUE] INDEX [CONCURRENTLY]。
func (g *Gen) CreateIndex(t *physical.Table, i *physical.Index, concurrently bool) string {
	var b strings.Builder
	b.WriteString("CREATE ")
	if i.Unique {
		b.WriteString("UNIQUE ")
	}
	b.WriteString("INDEX ")
	if concurrently {
		b.WriteString("CONCURRENTLY ")
	}
	b.WriteString(Ident(i.Name) + " ON " + g.tbl(t.Name) + " ")
	if i.Method != "" && i.Method != "btree" {
		b.WriteString("USING " + i.Method + " ")
	}
	b.WriteString(indexCols(i.Columns))
	if i.Unique && i.NullsNotDistinct {
		b.WriteString(" NULLS NOT DISTINCT")
	}
	if i.Where != "" {
		b.WriteString(" WHERE " + i.Where)
	}
	return b.String()
}

// RenameIndex 返回 ALTER INDEX IF EXISTS … RENAME TO …（重建索引换上新索引，ADR-535）。
func (g *Gen) RenameIndex(from, to string) string {
	return "ALTER INDEX IF EXISTS " + g.tbl(from) + " RENAME TO " + Ident(to)
}

// DropIndex 返回 DROP INDEX [CONCURRENTLY] IF EXISTS。
func (g *Gen) DropIndex(name string, concurrently bool) string {
	s := "DROP INDEX "
	if concurrently {
		s += "CONCURRENTLY "
	}
	return s + "IF EXISTS " + g.tbl(name)
}

// SetDefault 返回 SET DEFAULT。
func (g *Gen) SetDefault(t *physical.Table, c *physical.Column) string {
	return g.alter(t) + "ALTER COLUMN " + Ident(c.Name) + " SET DEFAULT " + *c.Default
}

// DropDefault 返回 DROP DEFAULT。
func (g *Gen) DropDefault(t *physical.Table, col string) string {
	return g.alter(t) + "ALTER COLUMN " + Ident(col) + " DROP DEFAULT"
}

// RenameTable 返回表改名。
func (g *Gen) RenameTable(old, new string) string {
	return "ALTER TABLE " + g.tbl(old) + " RENAME TO " + Ident(new)
}

// RenameColumn 返回列改名。
func (g *Gen) RenameColumn(t *physical.Table, old, new string) string {
	return g.alter(t) + "RENAME COLUMN " + Ident(old) + " TO " + Ident(new)
}

// AlterType 返回类型变更；using 为空时不带 USING。
func (g *Gen) AlterType(t *physical.Table, col, pgType, using string) string {
	s := g.alter(t) + "ALTER COLUMN " + Ident(col) + " TYPE " + pgType
	if using != "" {
		s += " USING " + using
	}
	return s
}

// AddNotNullNotValid 返回 ADD CONSTRAINT nn_… NOT NULL <列> NOT VALID（第 6.9 节）。
func (g *Gen) AddNotNullNotValid(t *physical.Table, c *physical.Column) string {
	return g.alter(t) + "ADD CONSTRAINT " + Ident(c.NotNullConstraint) + " NOT NULL " + Ident(c.Name) + " NOT VALID"
}

// ValidateConstraint 返回 VALIDATE CONSTRAINT。
func (g *Gen) ValidateConstraint(t *physical.Table, name string) string {
	return g.alter(t) + "VALIDATE CONSTRAINT " + Ident(name)
}

// DropConstraint 返回 DROP CONSTRAINT IF EXISTS。
func (g *Gen) DropConstraint(t *physical.Table, name string) string {
	return g.alter(t) + "DROP CONSTRAINT IF EXISTS " + Ident(name)
}

// MoveTableToTrash 把表移到 app_<key>_trash（删除对象，第 6.12 节）。
func (g *Gen) MoveTableToTrash(table string) string {
	return "ALTER TABLE " + g.tbl(table) + " SET SCHEMA " + Ident(g.Names.TrashSchema)
}

// LockTable 返回 switch 事务中的显式加锁（第 6.8.1 节）。
func (g *Gen) LockTable(table string) string {
	return "LOCK TABLE " + g.tbl(table) + " IN ACCESS EXCLUSIVE MODE"
}
