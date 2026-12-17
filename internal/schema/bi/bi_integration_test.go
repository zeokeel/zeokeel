package bi_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

type biEnv struct {
	env   *storetest.Env
	key   string
	names store.AppNames
	model *physical.Model
}

// newBIApp 建应用、系统表与业务表（按 biSource 编译），并执行首次开启 BI 的重建计划。
func newBIApp(t *testing.T) *biEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	src := st.ForKey(biSource(), key)
	app := st.AppKey(t, src, key)
	m, err := physical.Compile(app, physical.Options{Key: key, Content: st.Content(t, src), Policies: &st.Policies{}})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	m.BIViews = vs
	g, _ := ddl.New(key)
	ctx := context.Background()
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if err := sysdb.CreateSystemTables(ctx, tx, key, time.Now()); err != nil {
			return err
		}
		for _, id := range []string{st.CustomerID, st.OppID} {
			for _, s := range g.CreateTable(m.Tables[id]) {
				if _, err := tx.Exec(ctx, s); err != nil {
					return err
				}
			}
		}
		for _, s := range g.CreateTable(m.M2M[partnerID]) {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &biEnv{env: env, key: key, names: names, model: m}
	e.apply(t, physical.Empty(key), m, true)
	return e
}

// apply 在一个迁移器事务（switch 事务的等价物）中执行重建计划。
func (e *biEnv) apply(t *testing.T, cur, next *physical.Model, enabled bool) *bi.Plan {
	t.Helper()
	p, err := bi.PlanRebuild(e.key, cur, next, enabled)
	if err != nil {
		t.Fatal(err)
	}
	err = store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: e.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if err := p.ApplyDrop(ctx, tx); err != nil {
			return err
		}
		return p.ApplyCreate(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *biEnv) ownerExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	err := store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: e.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// biConn 以 zeokeel_bi_<key> 与密码连接。
func (e *biEnv) biConn(t *testing.T, password string) (*pgx.Conn, error) {
	t.Helper()
	u, err := url.Parse(e.env.MigratorDSN)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(e.names.BILogin, password)
	return pgx.Connect(context.Background(), u.String())
}

func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func TestIntegrationBILoginReadsViewsOnly(t *testing.T) {
	e := newBIApp(t)
	tbl := ddl.Qualified(e.names.Schema, "customer")
	cols := `(id, created_at, created_by, updated_at, updated_by, owner_id, row_version, name, phone, secret_note`
	e.ownerExec(t, `INSERT INTO `+tbl+` `+cols+`, deleted_at) VALUES
	  ('01900000-0000-7000-8000-000000000001', now(), '00000000-0000-7000-8000-000000000001', now(), '00000000-0000-7000-8000-000000000001', '00000000-0000-7000-8000-000000000001', 1, '甲', '13800000000', '备注', NULL),
	  ('01900000-0000-7000-8000-000000000002', now(), '00000000-0000-7000-8000-000000000001', now(), '00000000-0000-7000-8000-000000000001', '00000000-0000-7000-8000-000000000001', 1, '乙', NULL, NULL, now())`)

	// 重置密码前无法登录。
	if c, err := e.biConn(t, "anything"); err == nil {
		c.Close(context.Background())
		t.Fatal("未设置密码时不应能登录")
	}
	const pw = "bi-test-password-0123456789"
	if err := store.SetBILoginPassword(context.Background(), e.env.Migrator, e.key, pw); err != nil {
		t.Fatal(err)
	}
	c, err := e.biConn(t, pw)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	ctx := context.Background()
	var n int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM `+ddl.Qualified(e.names.BISchema, "customer")).Scan(&n); err != nil || n != 1 {
		t.Fatalf("视图只返回未删除的行：n=%d err=%v", n, err)
	}
	var note *string
	if err := c.QueryRow(ctx, `SELECT secret_note FROM `+ddl.Qualified(e.names.BISchema, "customer")).Scan(&note); err != nil || note == nil || *note != "备注" {
		t.Fatalf("includeSensitive 字段可读：%v %v", note, err)
	}
	if _, err := c.Exec(ctx, `SELECT phone FROM `+ddl.Qualified(e.names.BISchema, "customer")); pgCode(err) != "42703" {
		t.Fatalf("敏感字段不在视图中：%v", err)
	}
	if err := c.QueryRow(ctx, `SELECT count(*) FROM `+ddl.Qualified(e.names.BISchema, "opportunity__partners")).Scan(&n); err != nil || n != 0 {
		t.Fatalf("中间表视图：%v", err)
	}
	for _, s := range []string{e.names.Schema + ".customer", e.names.SysSchema + ".schema_snapshot"} {
		parts := strings.SplitN(s, ".", 2)
		if _, err := c.Exec(ctx, `SELECT 1 FROM `+ddl.Qualified(parts[0], parts[1])+` LIMIT 1`); pgCode(err) != "42501" {
			t.Errorf("BI 登录不得读取 %s：%v", s, err)
		}
	}
	if _, err := c.Exec(ctx, `INSERT INTO `+ddl.Qualified(e.names.BISchema, "customer")+` (id) VALUES (gen_random_uuid())`); err == nil {
		t.Error("BI 登录不得写入")
	}

	// 重置密码使旧密码立即失效。
	if err := store.SetBILoginPassword(ctx, e.env.Migrator, e.key, pw+"x"); err != nil {
		t.Fatal(err)
	}
	if c2, err := e.biConn(t, pw); err == nil {
		c2.Close(ctx)
		t.Error("旧密码应失效")
	}
}

func TestIntegrationBIRebuildAndDisable(t *testing.T) {
	e := newBIApp(t)
	ctx := context.Background()
	// 删除 customer 的 level 列前必须先删视图：模拟 switch 事务中 "ApplyDrop → 表结构变更 → ApplyCreate"。
	next := modelWithViewsKey(t, e.key, st.Join(biApplication, st.Replace(biCustomer(), "      level:\n        type: string\n        title: 等级\n        oneOf:\n          - {const: A, title: 重点}\n          - {const: B, title: 普通}\n        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n", ""), biOpportunity()))
	p, err := bi.PlanRebuild(e.key, e.model, next, true)
	if err != nil {
		t.Fatal(err)
	}
	err = store.MigratorTx(ctx, e.env.Migrator, store.MigratorTxOptions{Role: e.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if err := p.ApplyDrop(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ddl.Ident(e.names.OwnerRole)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "ALTER TABLE "+ddl.Qualified(e.names.Schema, "customer")+" DROP COLUMN level"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE NONE"); err != nil {
			return err
		}
		return p.ApplyCreate(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	var cols string
	if err := e.env.Migrator.QueryRow(ctx, `SELECT string_agg(a.attname, ',' ORDER BY a.attnum) FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
		 JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = 'customer' AND a.attnum > 0`, e.names.BISchema).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cols, "level") || !strings.Contains(cols, "secret_note") {
		t.Errorf("重建后的列 = %s", cols)
	}
	// 关闭 BI：删除全部视图，schema 保留。
	off := modelWithViewsKey(t, e.key, st.Join(st.Application, biCustomer(), biOpportunity()))
	e.apply(t, next, off, false)
	var views int
	var schemaExists bool
	if err := e.env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_views WHERE schemaname = $1`, e.names.BISchema).Scan(&views); err != nil || views != 0 {
		t.Errorf("关闭后视图数 = %d, %v", views, err)
	}
	if err := e.env.Migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, e.names.BISchema).Scan(&schemaExists); err != nil || !schemaExists {
		t.Errorf("schema 应保留：%v", err)
	}
}

func modelWithViewsKey(t *testing.T, key, src string) *physical.Model {
	t.Helper()
	src = st.ForKey(src, key)
	app := st.AppKey(t, src, key)
	m, err := physical.Compile(app, physical.Options{Key: key, Content: st.Content(t, src), Policies: &st.Policies{}})
	if err != nil {
		t.Fatal(err)
	}
	if m.BIViews, err = bi.Views(app, m); err != nil {
		t.Fatal(err)
	}
	return m
}
