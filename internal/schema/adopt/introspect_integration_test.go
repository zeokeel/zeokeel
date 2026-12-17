package adopt_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/adopt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

const group = "paas.example.com"

// legacyFixture 在平台库中建一个由 DBA 维护的业务 schema（第 10.9.6 节 local 连接），并授予应用 rw 角色只读权限。
func legacyFixture(t *testing.T) (env *storetest.Env, key, schema string) {
	t.Helper()
	env = storetest.New(t)
	key = env.NewApp(t)
	schema = "legacy_" + key
	su, err := pgxpool.New(t.Context(), env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer su.Close()
	rw := "zeokeel_app_" + key + "_rw"
	ddl := `
CREATE SCHEMA ` + schema + `;
SET search_path = ` + schema + `;
CREATE TYPE cust_level AS ENUM ('A', 'B', 'C');
CREATE DOMAIN short_code AS varchar(8);
CREATE TABLE customer_master (
  cust_no    bigint PRIMARY KEY,
  code       short_code NOT NULL,
  name       varchar(100) NOT NULL,
  level      cust_level,
  balance    numeric(12,2),
  ratio      double precision,
  active     boolean NOT NULL DEFAULT true,
  signed_on  date,
  last_visit timestamptz,
  local_ts   timestamp,
  extra      jsonb,
  created_at timestamptz,
  tags       text[],
  photo      bytea,
  "Mixed"    text
);
COMMENT ON TABLE customer_master IS '客户主数据
ERP 客户档案';
COMMENT ON COLUMN customer_master.name IS '客户名称';
CREATE TABLE no_pk (a int, b text);
CREATE TABLE composite (a int, b int, c text, PRIMARY KEY (a, b));
CREATE TABLE sales (id uuid NOT NULL, region text NOT NULL, amount numeric(18,2), PRIMARY KEY (id, region)) PARTITION BY LIST (region);
CREATE TABLE sales_east PARTITION OF sales FOR VALUES IN ('east');
CREATE TABLE "Orders" (order_id uuid PRIMARY KEY, title text);
CREATE VIEW customer_view AS SELECT cust_no, name FROM customer_master;
GRANT USAGE ON SCHEMA ` + schema + ` TO ` + rw + `;
GRANT SELECT ON ALL TABLES IN SCHEMA ` + schema + ` TO ` + rw + `;
INSERT INTO customer_master (cust_no, code, name, level, balance) VALUES (1001, 'C1', '华东一号', 'A', 12.50);
`
	if _, err := su.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		su, err := pgxpool.New(context.Background(), env.SuperuserDSN)
		if err == nil {
			_, _ = su.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
			su.Close()
		}
	})
	return env, key, schema
}

// asRW 以应用 rw 角色（local 连接的执行角色）在只读事务中执行 fn。
func asRW(t *testing.T, env *storetest.Env, key string, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	err := store.InTx(t.Context(), env.Runtime, store.TxOptions{Role: "zeokeel_app_" + key + "_rw",
		Session: store.SystemSession("adopt-test"), ReadOnly: true}, fn)
	if err != nil {
		t.Fatal(err)
	}
}

func TestListTablesAndReadTable(t *testing.T) {
	env, key, schema := legacyFixture(t)
	asRW(t, env, key, func(ctx context.Context, tx pgx.Tx) error {
		names, err := adopt.ListTables(ctx, tx, schema)
		if err != nil {
			t.Fatal(err)
		}
		// 普通表与分区父表；不含分区子表与视图
		if want := []string{"Orders", "composite", "customer_master", "no_pk", "sales"}; !slices.Equal(names, want) {
			t.Fatalf("tables = %v, want %v", names, want)
		}
		tb, err := adopt.ReadTable(ctx, tx, schema, "customer_master")
		if err != nil {
			t.Fatal(err)
		}
		if tb.Comment != "客户主数据\nERP 客户档案" || !slices.Equal(tb.PrimaryKey, []string{"cust_no"}) || len(tb.Columns) != 15 {
			t.Fatalf("table = %+v", tb)
		}
		byName := map[string]adopt.Column{}
		for _, c := range tb.Columns {
			byName[c.Name] = c
		}
		if c := byName["code"]; c.TypeName != "varchar" || c.Length != 8 || !c.NotNull {
			t.Errorf("domain column = %+v", c)
		}
		if c := byName["name"]; c.TypeName != "varchar" || c.Length != 100 || c.Comment != "客户名称" || c.Type != "character varying(100)" {
			t.Errorf("name = %+v", c)
		}
		if c := byName["level"]; c.TypeKind != 'e' || !slices.Equal(c.EnumLabels, []string{"A", "B", "C"}) {
			t.Errorf("enum = %+v", c)
		}
		if c := byName["balance"]; c.TypeName != "numeric" || c.Precision != 12 || c.Scale != 2 {
			t.Errorf("numeric = %+v", c)
		}
		if c := byName["tags"]; !c.IsArray {
			t.Errorf("array = %+v", c)
		}
		if c := byName["cust_no"]; c.TypeName != "int8" || !c.NotNull {
			t.Errorf("pk = %+v", c)
		}
		if c := byName["ratio"]; c.Length != -1 || c.Precision != -1 {
			t.Errorf("unconstrained = %+v", c)
		}
		if tb, err := adopt.ReadTable(ctx, tx, schema, "composite"); err != nil || !slices.Equal(tb.PrimaryKey, []string{"a", "b"}) {
			t.Fatalf("composite = %+v, %v", tb, err)
		}
		if _, err := adopt.ReadTable(ctx, tx, schema, "missing"); contract.AsError(err).Code != contract.CodeNotFound {
			t.Fatalf("missing table: %v", err)
		}
		if _, err := adopt.ReadTable(ctx, tx, schema, "customer_view"); contract.AsError(err).Code != contract.CodeNotFound {
			t.Fatalf("view must not be adoptable: %v", err)
		}
		return nil
	})
}

func TestAdopt(t *testing.T) {
	env, key, schema := legacyFixture(t)
	asRW(t, env, key, func(ctx context.Context, tx pgx.Tx) error {
		rep, err := adopt.Adopt(ctx, tx, adopt.Request{APIGroup: group, Connection: adopt.ConnLocal, Schema: schema,
			Names: map[string]string{"Orders": "order"}})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, r := range rep.Objects {
			names = append(names, r.Name)
		}
		if !slices.Equal(names, []string{"order", "customer_master"}) {
			t.Fatalf("objects = %v", names)
		}
		skipped := map[string]string{}
		for _, s := range rep.Skipped {
			skipped[s.Name] = s.Reason
		}
		if len(skipped) != 3 || !strings.Contains(skipped["no_pk"], "主键") || !strings.Contains(skipped["composite"], "主键") ||
			!strings.Contains(skipped["sales"], "主键") {
			t.Fatalf("skipped tables = %v", rep.Skipped)
		}
		cm := rep.Objects[1]
		if got := cm.Object.Metadata.Annotations[group+"/external"]; got != "local."+schema+".customer_master" {
			t.Fatalf("annotation = %q", got)
		}
		if !slices.Equal(cm.Object.Spec.Schema.Properties.Names(),
			[]string{"code", "name", "level", "balance", "ratio", "active", "signed_on", "last_visit", "local_ts", "extra"}) {
			t.Fatalf("fields = %v", cm.Object.Spec.Schema.Properties.Names())
		}
		if f := cm.Object.Spec.Schema.Properties.Get("code"); f.MaxLength == nil || *f.MaxLength != 8 {
			t.Fatalf("domain maxLength = %+v", f)
		}
		var cols []string
		for _, s := range cm.Skipped {
			cols = append(cols, s.Name)
		}
		if !slices.Equal(cols, []string{"created_at", "tags", "photo", "Mixed"}) {
			t.Fatalf("skipped columns = %v", cm.Skipped)
		}
		// 生成的全部对象与应用一起通过 DSL 校验
		src := []byte("apiVersion: paas.example.com/v1\nkind: Application\nmetadata:\n  name: " + key +
			"\n  title: 旧系统\nspec:\n  timezone: Asia/Shanghai\n")
		for _, r := range rep.Objects {
			src = append(append(src, "---\n"...), r.YAML...)
		}
		if res := dsl.ValidateSource(src, dsl.Options{APIGroup: group, Features: dsl.FeaturesAll}); !res.OK() {
			t.Fatalf("generated DSL invalid: %v\n%s", res.Diagnostics, src)
		}

		// 指定表；不存在的表报告为跳过
		rep, err = adopt.Adopt(ctx, tx, adopt.Request{APIGroup: group, Connection: adopt.ConnLocal, Schema: schema,
			Tables: []string{"customer_master", "nope"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Objects) != 1 || len(rep.Skipped) != 1 || rep.Skipped[0].Name != "nope" {
			t.Fatalf("report = %+v", rep)
		}
		// 同名对象：后一张表跳过
		rep, err = adopt.Adopt(ctx, tx, adopt.Request{APIGroup: group, Connection: adopt.ConnLocal, Schema: schema,
			Tables: []string{"customer_master", "Orders"}, Names: map[string]string{"Orders": "customer_master"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Objects) != 1 || len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0].Reason, "重复") {
			t.Fatalf("duplicate report = %+v", rep)
		}
		return nil
	})
}

func TestAdopt_RejectsPlatformSchemas(t *testing.T) {
	env, key, _ := legacyFixture(t)
	asRW(t, env, key, func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []string{"platform", "app_" + key, "app_" + key + "_sys", "pg_catalog", "information_schema", ""} {
			_, err := adopt.Adopt(ctx, tx, adopt.Request{APIGroup: group, Connection: adopt.ConnLocal, Schema: s})
			if contract.AsError(err).Code != contract.CodeInvalidInput {
				t.Errorf("schema %q: err = %v", s, err)
			}
		}
		_, err := adopt.Adopt(ctx, tx, adopt.Request{APIGroup: group, Connection: adopt.ConnLocal, Schema: "no_such_schema"})
		if contract.AsError(err).Code != contract.CodeNotFound {
			t.Errorf("missing schema: err = %v", err)
		}
		return nil
	})
}
