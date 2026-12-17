package ddl_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
)

func TestTransitionTrigger(t *testing.T) {
	g := gen(t)
	fn := g.TransitionFunction("tg_a_b", []string{`IF NEW."region" IS NULL THEN NEW."region" := 'east'::text; END IF;`})
	for _, s := range []string{`CREATE OR REPLACE FUNCTION "app_crm_sys"."tg_a_b"() RETURNS trigger`, "LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp",
		`NEW."region" := 'east'::text`, "RETURN NEW;"} {
		if !strings.Contains(fn, s) {
			t.Errorf("函数缺少 %q:\n%s", s, fn)
		}
	}
	// 函数体中出现定界符时换一个。
	if fn2 := g.TransitionFunction("tg", []string{"-- $tg$"}); strings.Count(fn2, "$tg$") != 1 {
		t.Errorf("定界符冲突:\n%s", fn2)
	}
	if got := g.CreateTrigger("opportunity", "tg_a_b"); got != `CREATE TRIGGER "tg_a_b" BEFORE INSERT OR UPDATE ON "app_crm"."opportunity" FOR EACH ROW EXECUTE FUNCTION "app_crm_sys"."tg_a_b"()` {
		t.Error(got)
	}
	d := g.DropTrigger("opportunity", "tg_a_b")
	if len(d) != 2 || d[0] != `DROP TRIGGER IF EXISTS "tg_a_b" ON "app_crm"."opportunity"` || d[1] != `DROP FUNCTION IF EXISTS "app_crm_sys"."tg_a_b"()` {
		t.Error(d)
	}
}

func TestTrashAndBackupStatements(t *testing.T) {
	g := gen(t)
	got := g.InsertTrash(ddl.TrashEntry{Kind: "column", ObjectID: "obj_1", FieldID: "fld_1", OriginalName: "phone", TrashName: "_trash_x",
		Removed: []ddl.RemovedConstraint{{Kind: "default", Name: "phone", DDL: "ALTER … 'it''s'"}}, Definition: []byte(`{"field":"it's"}`),
		MigrationID: "mig_1", Days: 30})
	for _, s := range []string{`INSERT INTO "app_crm_sys"."trash"`, "'column'", "'fld_1'", "'_trash_x'", "interval '30 days'", "'trashed'",
		`FROM "app_crm_sys"."migration" m WHERE m.id = 'mig_1'`, "NOT EXISTS", `'{"field":"it''s"}'::jsonb`, `ALTER … ''it''''s''`} {
		if !strings.Contains(got, s) {
			t.Errorf("缺少 %q:\n%s", s, got)
		}
	}
	nofield := g.InsertTrash(ddl.TrashEntry{Kind: "backup", ObjectID: "obj_1", OriginalName: "t", TrashName: "bak", MigrationID: "m", Days: 7})
	if !strings.Contains(nofield, "NULL, 't'") || !strings.Contains(nofield, "'[]'::jsonb") {
		t.Errorf("备份登记:\n%s", nofield)
	}
	if got := g.CreateBackup("opportunity", "bak_a_b"); got != `CREATE TABLE IF NOT EXISTS "app_crm_trash"."bak_a_b" (LIKE "app_crm"."opportunity" INCLUDING DEFAULTS)` {
		t.Error(got)
	}
	if got := g.CopyBackup("opportunity", "bak_a_b"); got != `INSERT INTO "app_crm_trash"."bak_a_b" SELECT * FROM "app_crm"."opportunity"` {
		t.Error(got)
	}
	if got := g.TruncateBackup("bak_a_b"); got != `TRUNCATE "app_crm_trash"."bak_a_b"` {
		t.Error(got)
	}
	if got := g.DropTrashTable("x"); got != `DROP TABLE IF EXISTS "app_crm_trash"."x"` {
		t.Error(got)
	}
	if got := g.DropColumn("opportunity", "_trash_x"); got != `ALTER TABLE "app_crm"."opportunity" DROP COLUMN IF EXISTS "_trash_x"` {
		t.Error(got)
	}
	if got := g.RestoreTableFromTrash("opportunity"); got != `ALTER TABLE "app_crm_trash"."opportunity" SET SCHEMA "app_crm"` {
		t.Error(got)
	}
	if got := g.MarkTrash("purged", "0193"); got != `UPDATE "app_crm_sys"."trash" SET status = 'purged', purged_at = now() WHERE id = '0193'` {
		t.Error(got)
	}
	if got := g.MarkTrash("restored", "0193"); !strings.Contains(got, "restored_at = now()") {
		t.Error(got)
	}
}

// 汇总函数（第 7.7 节）：以 migrator 创建（SECURITY DEFINER、search_path 固定），撤销 PUBLIC、只授予 rw；之后切回 owner。
func TestRollupFunction(t *testing.T) {
	g := gen(t)
	stmts := g.RollupFunction("rollup_a_b", `UPDATE "app_crm"."customer" SET "n" = 1 WHERE "id" = $1`)
	want := []string{
		`SET LOCAL ROLE "zeokeel_app_crm_migrator"`,
		`CREATE OR REPLACE FUNCTION "app_crm_sys"."rollup_a_b"(p uuid) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$UPDATE "app_crm"."customer" SET "n" = 1 WHERE "id" = $1$fn$`,
		`REVOKE ALL ON FUNCTION "app_crm_sys"."rollup_a_b"(uuid) FROM PUBLIC`,
		`GRANT EXECUTE ON FUNCTION "app_crm_sys"."rollup_a_b"(uuid) TO "zeokeel_app_crm_rw"`,
		`SET LOCAL ROLE "zeokeel_app_crm_owner"`,
	}
	if strings.Join(stmts, "\n;\n") != strings.Join(want, "\n;\n") {
		t.Fatalf("语句 =\n%s", strings.Join(stmts, "\n;\n"))
	}
	if fn := g.RollupFunction("r", "-- $fn$"); strings.Count(fn[1], "$fn$") != 1 {
		t.Errorf("定界符冲突: %s", fn[1])
	}
	d := g.DropRollupFunction("rollup_a_b")
	if strings.Join(d, ";") != `SET LOCAL ROLE "zeokeel_app_crm_migrator";DROP FUNCTION IF EXISTS "app_crm_sys"."rollup_a_b"(uuid);SET LOCAL ROLE "zeokeel_app_crm_owner"` {
		t.Error(d)
	}
}
