package ddl_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func model(t *testing.T) *physical.Model {
	t.Helper()
	src := st.Join(st.Application, st.Customer, st.Opportunity)
	m, err := physical.Compile(st.App(t, src), physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gen(t *testing.T) *ddl.Gen {
	g, err := ddl.New(st.Key)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNewRejectsBadKey(t *testing.T) {
	if _, err := ddl.New("Bad-Key"); err == nil {
		t.Fatal("非法 key 应报错")
	}
}

func TestCreateTable(t *testing.T) {
	m := model(t)
	got := strings.Join(gen(t).CreateTable(m.Tables[st.OppID]), ";\n")
	want := `CREATE TABLE "app_crm"."opportunity" (
  "id" uuid NOT NULL DEFAULT uuidv7(),
  "created_at" timestamptz NOT NULL,
  "created_by" uuid NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "updated_by" uuid NOT NULL,
  "owner_id" uuid,
  "row_version" bigint NOT NULL DEFAULT 1,
  "deleted_at" timestamptz,
  "deleted_by" uuid,
  "_calc_rev" integer NOT NULL DEFAULT 0,
  "name" text,
  "customer" uuid,
  "amount" numeric(18,2),
  "quantity" bigint DEFAULT 1,
  "stage" text DEFAULT 'lead'::text,
  CONSTRAINT "pk_t9q2w7e410" PRIMARY KEY ("id")
);
CREATE INDEX "ix_t9q2w7e410_sys_owner" ON "app_crm"."opportunity" ("owner_id", "id");
CREATE INDEX "ix_t9q2w7e410_sys_upd" ON "app_crm"."opportunity" ("updated_at" DESC, "id" DESC);
CREATE INDEX "ix_t9q2w7e410_sys_crt" ON "app_crm"."opportunity" ("created_at" DESC, "id" DESC);
CREATE INDEX "ix_t9q2w7e410_t9q2w7e412" ON "app_crm"."opportunity" ("customer", "id");
CREATE INDEX "ix_t9q2w7e410_t9q2w7e420" ON "app_crm"."opportunity" ("customer", "stage", "id");
CREATE UNIQUE INDEX "ux_t9q2w7e410_t9q2w7e421" ON "app_crm"."opportunity" ("name") WHERE deleted_at IS NULL;
ALTER TABLE "app_crm"."opportunity" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "app_crm"."opportunity" FORCE ROW LEVEL SECURITY;
CREATE POLICY "rls_t9q2w7e410" ON "app_crm"."opportunity" AS PERMISSIVE FOR ALL TO "zeokeel_app_crm_rw"
  USING (owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)
  WITH CHECK (true)`
	if got != want {
		t.Fatalf("CREATE TABLE:\n%s\n\n期望:\n%s", got, want)
	}
}

func TestStatements(t *testing.T) {
	m := model(t)
	g := gen(t)
	opp := m.Tables[st.OppID]
	name := opp.Column("name")
	name.NotNull, name.NotNullConstraint = true, "nn_t9q2w7e410_t9q2w7e411"
	d := "'x'::text"
	name.Default = &d
	cases := map[string]string{
		g.AddForeignKey(opp, opp.ForeignKeys[0]):             `ALTER TABLE "app_crm"."opportunity" ADD CONSTRAINT "fk_t9q2w7e410_t9q2w7e412" FOREIGN KEY ("customer") REFERENCES "app_crm"."customer" ("id") ON DELETE RESTRICT`,
		g.AddColumn(opp, opp.Column("amount")):               `ALTER TABLE "app_crm"."opportunity" ADD COLUMN "amount" numeric(18,2)`,
		g.AddColumn(opp, name):                               `ALTER TABLE "app_crm"."opportunity" ADD COLUMN "name" text CONSTRAINT "nn_t9q2w7e410_t9q2w7e411" NOT NULL DEFAULT 'x'::text`,
		g.CreateIndex(opp, opp.Index(st.OppIdxID), true):     `CREATE INDEX CONCURRENTLY "ix_t9q2w7e410_t9q2w7e420" ON "app_crm"."opportunity" ("customer", "stage", "id")`,
		g.CreateIndex(opp, opp.Index(st.OppUniqIdxID), true): `CREATE UNIQUE INDEX CONCURRENTLY "ux_t9q2w7e410_t9q2w7e421" ON "app_crm"."opportunity" ("name") WHERE deleted_at IS NULL`,
		g.DropIndex("ix_a", true):                            `DROP INDEX CONCURRENTLY IF EXISTS "app_crm"."ix_a"`,
		g.DropIndex("ix_a", false):                           `DROP INDEX IF EXISTS "app_crm"."ix_a"`,
		g.RenameIndex("ix_a_zkn", "ix_a"):                    `ALTER INDEX IF EXISTS "app_crm"."ix_a_zkn" RENAME TO "ix_a"`,
		g.SetDefault(opp, name):                              `ALTER TABLE "app_crm"."opportunity" ALTER COLUMN "name" SET DEFAULT 'x'::text`,
		g.DropDefault(opp, "name"):                           `ALTER TABLE "app_crm"."opportunity" ALTER COLUMN "name" DROP DEFAULT`,
		g.RenameTable("opportunity", "deal"):                 `ALTER TABLE "app_crm"."opportunity" RENAME TO "deal"`,
		g.RenameColumn(opp, "name", "title"):                 `ALTER TABLE "app_crm"."opportunity" RENAME COLUMN "name" TO "title"`,
		g.AlterType(opp, "amount", "numeric(20,2)", ""):      `ALTER TABLE "app_crm"."opportunity" ALTER COLUMN "amount" TYPE numeric(20,2)`,
		g.AlterType(opp, "amount", "text", `"amount"::text`): `ALTER TABLE "app_crm"."opportunity" ALTER COLUMN "amount" TYPE text USING "amount"::text`,
		g.AddNotNullNotValid(opp, name):                      `ALTER TABLE "app_crm"."opportunity" ADD CONSTRAINT "nn_t9q2w7e410_t9q2w7e411" NOT NULL "name" NOT VALID`,
		g.ValidateConstraint(opp, "nn_x"):                    `ALTER TABLE "app_crm"."opportunity" VALIDATE CONSTRAINT "nn_x"`,
		g.DropConstraint(opp, "nn_x"):                        `ALTER TABLE "app_crm"."opportunity" DROP CONSTRAINT IF EXISTS "nn_x"`,
		g.AlterPolicy(opp, opp.Policies[0]):                  `ALTER POLICY "rls_t9q2w7e410" ON "app_crm"."opportunity" TO "zeokeel_app_crm_rw" USING (owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid) WITH CHECK (true)`,
		g.MoveTableToTrash("opportunity"):                    `ALTER TABLE "app_crm"."opportunity" SET SCHEMA "app_crm_trash"`,
		g.LockTable("opportunity"):                           `LOCK TABLE "app_crm"."opportunity" IN ACCESS EXCLUSIVE MODE`,
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("\n得到 %s\n期望 %s", got, want)
		}
	}
}

func TestGINIndex(t *testing.T) {
	g := gen(t)
	tb := &physical.Table{Name: "p"}
	got := g.CreateIndex(tb, &physical.Index{Name: "gx_a", Columns: []string{"tags"}, Method: "gin"}, false)
	if got != `CREATE INDEX "gx_a" ON "app_crm"."p" USING gin ("tags")` {
		t.Fatal(got)
	}
}

func TestUniqueIndexNullsNotDistinct(t *testing.T) {
	g := gen(t)
	tb := &physical.Table{Name: "p"}
	got := g.CreateIndex(tb, &physical.Index{Name: "ux_a", Columns: []string{"a", "b"}, Unique: true, NullsNotDistinct: true,
		Where: physical.UniqueWhere}, false)
	if got != `CREATE UNIQUE INDEX "ux_a" ON "app_crm"."p" ("a", "b") NULLS NOT DISTINCT WHERE deleted_at IS NULL` {
		t.Fatal(got)
	}
}

// CreateTableBase 不含 RLS 策略（迁移计划在 switch 改名之后创建策略，ADR-466）；CreateTable = CreateTableBase + 策略。
func TestCreateTableBaseAndDropPolicy(t *testing.T) {
	g := gen(t)
	opp := model(t).Tables[st.OppID]
	base := g.CreateTableBase(opp)
	if s := strings.Join(base, "\n"); strings.Contains(s, "CREATE POLICY") || !strings.Contains(s, "FORCE ROW LEVEL SECURITY") {
		t.Fatalf("CreateTableBase:\n%s", s)
	}
	full := g.CreateTable(opp)
	if len(full) != len(base)+len(opp.Policies) || full[len(full)-1] != g.CreatePolicy(opp, opp.Policies[len(opp.Policies)-1]) {
		t.Fatalf("CreateTable:\n%s", strings.Join(full, "\n"))
	}
	if got := g.DropPolicy("opportunity", "rls_x"); got != `DROP POLICY IF EXISTS "rls_x" ON "app_crm"."opportunity"` {
		t.Fatal(got)
	}
}
