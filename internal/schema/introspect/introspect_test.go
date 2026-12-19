package introspect_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

func TestNormalize(t *testing.T) {
	cases := [][2]string{
		{"'lead'::text", "lead"},
		{"'-5'::bigint", "-5"},
		{"(deleted_at IS NULL)", "deleted_at is null"},
		{"owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid",
			"(owner_id = (NULLIF(current_setting('zeokeel.user_id'::text, true), ''::text))::uuid)"},
	}
	for _, c := range cases {
		if introspect.NormalizeExpr(c[0]) != introspect.NormalizeExpr(c[1]) {
			t.Errorf("%q 与 %q 规范化后应相等: %q / %q", c[0], c[1], introspect.NormalizeExpr(c[0]), introspect.NormalizeExpr(c[1]))
		}
	}
	if introspect.NormalizeExpr("'a'::text") == introspect.NormalizeExpr("'b'::text") {
		t.Error("不同常量不应相等")
	}
	if introspect.NormalizeType("timestamp with time zone") != "timestamptz" || introspect.NormalizeType("time without time zone") != "time" ||
		introspect.NormalizeType("numeric(18,2)") != "numeric(18,2)" {
		t.Error("NormalizeType")
	}
}

func TestCompareDetectsDifferences(t *testing.T) {
	m := compile(t)
	if d := introspect.Compare(m, clone(t, m)); len(d) != 0 {
		t.Fatalf("相同模型不应有差异: %v", d)
	}
	actual := clone(t, m)
	opp := actual.TableByName("opportunity")
	opp.Indexes = opp.Indexes[:len(opp.Indexes)-1]
	opp.Columns[len(opp.Columns)-1].PGType = "integer"
	opp.Indexes = append(opp.Indexes, &physical.Index{Name: "my_idx", Columns: []string{"name"}, Method: "btree"})
	opp.Columns = append(opp.Columns, &physical.Column{Name: "extra", PGType: "text"})
	diffs := introspect.Compare(m, actual)
	text := introspect.Differences(diffs).String()
	for _, want := range []string{"缺少索引 opportunity.ux_t9q2w7e410_t9q2w7e421", "列 opportunity.stage 定义不同", "多出索引 opportunity.my_idx", "多出列 opportunity.extra"} {
		if !strings.Contains(text, want) {
			t.Errorf("差异中应包含 %q:\n%s", want, text)
		}
	}
	if !introspect.Differences(diffs).Blocking() {
		t.Error("缺少或定义不同应阻止迁移")
	}
	extraOnly := introspect.Compare(m, func() *physical.Model {
		a := clone(t, m)
		a.TableByName("customer").Indexes = append(a.TableByName("customer").Indexes, &physical.Index{Name: "my_idx2", Columns: []string{"name"}, Method: "btree"})
		return a
	}())
	if len(extraOnly) != 1 || introspect.Differences(extraOnly).Blocking() {
		t.Errorf("多出的非托管索引只报告、不阻止: %v", extraOnly)
	}
	managed := clone(t, m)
	managed.TableByName("customer").Indexes = append(managed.TableByName("customer").Indexes, &physical.Index{Name: "ix_zzz", Columns: []string{"name"}, Method: "btree"})
	if !introspect.Differences(introspect.Compare(m, managed)).Blocking() {
		t.Error("多出的托管前缀索引应阻止")
	}
}

func compile(t *testing.T) *physical.Model {
	t.Helper()
	src := st.Join(st.Application, st.Customer, st.Opportunity, st.RoleSales)
	m, err := physical.Compile(st.App(t, src), physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func clone(t *testing.T, m *physical.Model) *physical.Model {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	c, err := physical.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestReadMatchesModel：在 PG 19 上按模型建表后，introspect 读取的结构与模型一致。
func TestReadMatchesModel(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	src := strings.ReplaceAll(st.Join(st.Application, st.Customer, st.Opportunity, st.RoleSales), "name: crm\n", "name: "+key+"\n")
	m, err := physical.Compile(st.AppKey(t, src, key), physical.Options{Key: key, Content: st.Content(t, src), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	// 一个唯一索引设为 NULLS NOT DISTINCT（ADR-065）：读回后属性一致
	var nnd string
	for _, ix := range m.Tables[st.OppID].Indexes {
		if ix.Unique && !ix.Primary {
			ix.NullsNotDistinct, nnd = true, ix.Name
			break
		}
	}
	if nnd == "" {
		t.Fatal("夹具缺少唯一索引")
	}
	g, _ := ddl.New(key)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		var stmts []string
		for _, id := range []string{st.CustomerID, st.OppID} {
			stmts = append(stmts, g.CreateTable(m.Tables[id])...)
		}
		stmts = append(stmts, g.AddForeignKey(m.Tables[st.OppID], m.Tables[st.OppID].ForeignKeys[0]))
		for _, s := range stmts {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var actual *physical.Model
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		actual, err = introspect.Read(ctx, tx, key)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if d := introspect.Compare(m, actual); len(d) != 0 {
		t.Fatalf("实际结构与模型不一致:\n%s", introspect.Differences(d))
	}
	opp := actual.TableByName("opportunity")
	if ix := findIndex(opp.Indexes, nnd); ix == nil || !ix.NullsNotDistinct {
		t.Fatalf("索引 %s 应读回 NULLS NOT DISTINCT：%+v", nnd, ix)
	}
	if !opp.RLS || len(opp.Policies) != 1 || opp.Policies[0].Roles[0] != names.RWRole {
		t.Fatalf("RLS = %+v", opp)
	}

	// 索引与约束状态（续跑的完成条件，第 6.8.2 节）。
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		ok, valid, err := introspect.IndexState(ctx, tx, names.Schema, "ux_t9q2w7e410_t9q2w7e421")
		if err != nil || !ok || !valid {
			t.Errorf("索引状态 = %v %v %v", ok, valid, err)
		}
		ok, _, _ = introspect.IndexState(ctx, tx, names.Schema, "nope")
		if ok {
			t.Error("不存在的索引")
		}
		ok, validated, err := introspect.ConstraintState(ctx, tx, names.Schema, "opportunity", "fk_t9q2w7e410_t9q2w7e412")
		if err != nil || !ok || !validated {
			t.Errorf("约束状态 = %v %v %v", ok, validated, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func findIndex(ixs []*physical.Index, name string) *physical.Index {
	for _, ix := range ixs {
		if ix.Name == name {
			return ix
		}
	}
	return nil
}

// 列名是 SQL 保留字（如 order）时，读回的索引列名不带引号，与模型一致；不应报告为漂移（demo 环境 order_line 误报）。
func TestReadIndexReservedColumnUnquoted(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []string{
			`CREATE TABLE ` + names.Schema + `.order_line (id uuid PRIMARY KEY, "order" uuid, item_name text)`,
			`CREATE INDEX ix_a ON ` + names.Schema + `.order_line ("order")`,
			`CREATE INDEX ix_b ON ` + names.Schema + `.order_line ("order", item_name DESC)`,
			`CREATE INDEX ix_c ON ` + names.Schema + `.order_line (lower(item_name))`,
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var actual *physical.Model
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		actual, err = introspect.Read(ctx, tx, key)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ol := actual.TableByName("order_line")
	want := map[string]string{"ix_a": "order", "ix_b": "order,item_name DESC", "ix_c": "lower(item_name)"}
	for n, w := range want {
		ix := findIndex(ol.Indexes, n)
		if ix == nil || strings.Join(ix.Columns, ",") != w {
			t.Errorf("索引 %s 列 = %+v，期望 %s", n, ix, w)
		}
	}
}
