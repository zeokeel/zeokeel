package ddl

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

func (g *Gen) sys(name string) string   { return Qualified(g.Names.SysSchema, name) }
func (g *Gen) trash(name string) string { return Qualified(g.Names.TrashSchema, name) }

// TransitionFunction 返回过渡触发器函数（第 6.9 节）：body 为 plpgsql 语句，依次执行后 RETURN NEW。
// 函数放在 app_<key>_sys，search_path 固定；定界符与函数体冲突时换用其他定界符。
func (g *Gen) TransitionFunction(name string, body []string) string {
	text := strings.Join(body, "\n  ")
	tag := "$tg$"
	for i := 0; strings.Contains(text, tag); i++ {
		tag = fmt.Sprintf("$tg%d$", i)
	}
	return "CREATE OR REPLACE FUNCTION " + g.sys(name) + "() RETURNS trigger\nLANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS " + tag +
		"\nBEGIN\n  " + text + "\n  RETURN NEW;\nEND\n" + tag
}

// CreateTrigger 返回 BEFORE INSERT OR UPDATE 的过渡触发器。
func (g *Gen) CreateTrigger(table, name string) string {
	return "CREATE TRIGGER " + Ident(name) + " BEFORE INSERT OR UPDATE ON " + g.tbl(table) + " FOR EACH ROW EXECUTE FUNCTION " + g.sys(name) + "()"
}

// DropTrigger 返回删除过渡触发器与其函数的语句（contract）。
func (g *Gen) DropTrigger(table, name string) []string {
	return []string{"DROP TRIGGER IF EXISTS " + Ident(name) + " ON " + g.tbl(table), "DROP FUNCTION IF EXISTS " + g.sys(name) + "()"}
}

// RemovedConstraint 是删除前的约束、默认值、索引、外键定义（trash.removed_constraints 的一项）。
// DDL 按原名（恢复后的名字）重建。
type RemovedConstraint struct {
	Kind string `json:"kind"` // index | foreign_key | not_null | default
	Name string `json:"name"`
	DDL  string `json:"ddl"`
}

// TrashEntry 是回收站登记（app_<key>_sys.trash 的一行）。
type TrashEntry struct {
	Kind         string // column | table | backup
	ObjectID     string
	FieldID      string
	OriginalName string
	TrashName    string
	Removed      []RemovedConstraint
	Definition   json.RawMessage
	MigrationID  string
	Days         int // retention.trashDays
}

// InsertTrash 返回回收站登记语句：deleted_by 取迁移的创建者，purge_after = now() + Days 天；同一迁移重复执行不重复登记。
func (g *Gen) InsertTrash(e TrashEntry) string {
	removed := e.Removed
	if removed == nil {
		removed = []RemovedConstraint{}
	}
	rb, _ := json.Marshal(removed)
	def := "NULL"
	if len(e.Definition) > 0 {
		def = physical.Quote(string(e.Definition)) + "::jsonb"
	}
	field := "NULL"
	if e.FieldID != "" {
		field = physical.Quote(e.FieldID)
	}
	t := g.sys("trash")
	return fmt.Sprintf(`INSERT INTO %s (id, kind, object_id, field_id, original_name, trash_name, removed_constraints, definition, migration_id,
  deleted_by, deleted_at, purge_after, status)
SELECT uuidv7(), %s, %s, %s, %s, %s, %s::jsonb, %s, m.id, m.created_by, now(), now() + interval '%d days', 'trashed'
  FROM %s m WHERE m.id = %s
   AND NOT EXISTS (SELECT 1 FROM %s x WHERE x.migration_id = m.id AND x.kind = %s AND x.trash_name = %s)`,
		t, physical.Quote(e.Kind), physical.Quote(e.ObjectID), field, physical.Quote(e.OriginalName), physical.Quote(e.TrashName),
		physical.Quote(string(rb)), def, e.Days, g.sys("migration"), physical.Quote(e.MigrationID), t, physical.Quote(e.Kind), physical.Quote(e.TrashName))
}

// MarkTrash 把回收站登记置为 purged 或 restored。
func (g *Gen) MarkTrash(status, id string) string {
	col := "purged_at"
	if status == "restored" {
		col = "restored_at"
	}
	return "UPDATE " + g.sys("trash") + " SET status = " + physical.Quote(status) + ", " + col + " = now() WHERE id = " + physical.Quote(id)
}

// CreateBackup 返回备份表的建表语句（第 6.16 节，以 owner 执行）。
func (g *Gen) CreateBackup(table, backup string) string {
	return "CREATE TABLE IF NOT EXISTS " + g.trash(backup) + " (LIKE " + g.tbl(table) + " INCLUDING DEFAULTS)"
}

// TruncateBackup 清空备份表（续跑时重新复制）。
func (g *Gen) TruncateBackup(backup string) string { return "TRUNCATE " + g.trash(backup) }

// CopyBackup 复制数据到备份表（以 migrator 执行）。
func (g *Gen) CopyBackup(table, backup string) string {
	return "INSERT INTO " + g.trash(backup) + " SELECT * FROM " + g.tbl(table)
}

// DropTrashTable 物理删除回收站中的表或备份表（purge）。
func (g *Gen) DropTrashTable(name string) string { return "DROP TABLE IF EXISTS " + g.trash(name) }

// DropColumn 物理删除列（purge 回收站中的列）。
func (g *Gen) DropColumn(table, col string) string {
	return "ALTER TABLE " + g.tbl(table) + " DROP COLUMN IF EXISTS " + Ident(col)
}

// RestoreTableFromTrash 把回收站中的表移回业务 schema（trash.restore）。
func (g *Gen) RestoreTableFromTrash(table string) string {
	return "ALTER TABLE " + g.trash(table) + " SET SCHEMA " + Ident(g.Names.Schema)
}

// RollupFunction 返回创建（或替换）汇总函数的语句（第 7.7 节）：以 zeokeel_app_<key>_migrator 创建
// （SECURITY DEFINER，属主具有 BYPASSRLS），search_path 固定，撤销 PUBLIC 的 EXECUTE、只授予 rw，最后切回 owner。
// body 是物理模型中的函数体（参数为 $1）。
func (g *Gen) RollupFunction(name, body string) []string {
	tag := "$fn$"
	for i := 0; strings.Contains(body, tag); i++ {
		tag = fmt.Sprintf("$fn%d$", i)
	}
	fn := g.sys(name)
	return []string{
		"SET LOCAL ROLE " + Ident(g.Names.MigratorRole),
		"CREATE OR REPLACE FUNCTION " + fn + "(p uuid) RETURNS void\nLANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS " + tag + body + tag,
		"REVOKE ALL ON FUNCTION " + fn + "(uuid) FROM PUBLIC",
		"GRANT EXECUTE ON FUNCTION " + fn + "(uuid) TO " + Ident(g.Names.RWRole),
		"SET LOCAL ROLE " + Ident(g.Names.OwnerRole),
	}
}

// DropRollupFunction 返回删除汇总函数的语句（属主为 migrator）。
func (g *Gen) DropRollupFunction(name string) []string {
	return []string{"SET LOCAL ROLE " + Ident(g.Names.MigratorRole), "DROP FUNCTION IF EXISTS " + g.sys(name) + "(uuid)",
		"SET LOCAL ROLE " + Ident(g.Names.OwnerRole)}
}
