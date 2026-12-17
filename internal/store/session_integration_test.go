package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	u1    = "0193b2c4-0000-7000-8000-0000000000a1"
	u2    = "0193b2c4-0000-7000-8000-0000000000a2"
	dept1 = "0193b2c4-0000-7000-8000-0000000000d1"
)

func singleConnPool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestRuntimeSessionsAndRLS(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	rt := singleConnPool(t, d.runtimeDSN)
	mig := newPool(t, d.migratorDSN)

	t.Run("runtime 自身没有对象权限", func(t *testing.T) {
		var n int
		err := rt.QueryRow(ctx, `SELECT count(*) FROM platform.setting`).Scan(&n)
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("未 SET ROLE 时应无权限, got %v", err)
		}
		err = InTx(ctx, rt, TxOptions{Role: RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error { return nil })
		if err == nil {
			t.Fatal("runtime 不能切换到 zeokeel_platform_owner")
		}
		err = InTx(ctx, rt, TxOptions{Role: "postgres"}, func(ctx context.Context, tx pgx.Tx) error { return nil })
		if err == nil {
			t.Fatal("非白名单角色名应拒绝")
		}
	})

	t.Run("平台事务只设置 user_id、request_id，事务结束后还原", func(t *testing.T) {
		sess := Session{UserID: u1, RoleIDs: []string{"rol_x"}, DeptIDs: []string{dept1}, RequestID: "req-1"}
		err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
			var user, uid, req string
			var roles *string
			err := tx.QueryRow(ctx, `SELECT current_user, current_setting('zeokeel.user_id', true), current_setting('zeokeel.request_id', true),
  nullif(current_setting('zeokeel.role_ids', true), '')`).Scan(&user, &uid, &req, &roles)
			if err != nil {
				return err
			}
			if user != RolePlatformRW || uid != u1 || req != "req-1" || roles != nil {
				t.Errorf("会话状态错误: user=%s uid=%s req=%s roles=%v", user, uid, req, roles)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var user, uid string
		_ = rt.QueryRow(ctx, `SELECT current_user, coalesce(current_setting('zeokeel.user_id', true), '')`).Scan(&user, &uid)
		if user != RoleRuntime || uid != "" {
			t.Fatalf("连接归还后残留状态: user=%s uid=%q", user, uid)
		}
	})

	t.Run("fn 出错时回滚", func(t *testing.T) {
		boom := errors.New("boom")
		err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('t.rollback', '1', now())`); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		err = InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := GetSetting(ctx, tx, "t.rollback")
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("应已回滚, got %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("只读事务与语句超时", func(t *testing.T) {
		err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW, ReadOnly: true, StatementTimeout: 1500 * time.Millisecond},
			func(ctx context.Context, tx pgx.Tx) error {
				var st string
				_ = tx.QueryRow(ctx, `SHOW statement_timeout`).Scan(&st)
				if st != "1500ms" {
					t.Errorf("statement_timeout = %s", st)
				}
				_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('t.ro', '1', now())`)
				return err
			})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("只读事务中写入应失败, got %v", err)
		}
	})

	provisionApp(t, mig, "crm")
	n, _ := AppNamesFor("crm")

	// 以应用 owner 建一张强制 RLS 的业务表（模拟迁移引擎），策略读取第 8.10 节的 U、R、D。
	err := MigratorTx(ctx, mig, MigratorTxOptions{Role: n.OwnerRole, LockTimeout: 200 * time.Millisecond}, func(ctx context.Context, tx pgx.Tx) error {
		var lt string
		_ = tx.QueryRow(ctx, `SHOW lock_timeout`).Scan(&lt)
		if lt != "200ms" {
			t.Errorf("lock_timeout = %s", lt)
		}
		if err := CreateRoundHalfEven(ctx, tx, "crm"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
CREATE TABLE app_crm.opportunity (id int PRIMARY KEY, owner_id uuid, dept_id uuid, updated_by uuid, updated_at timestamptz NOT NULL DEFAULT now());
ALTER TABLE app_crm.opportunity ENABLE ROW LEVEL SECURITY;
ALTER TABLE app_crm.opportunity FORCE ROW LEVEL SECURITY;
CREATE POLICY rls_t9q2w7e4r5 ON app_crm.opportunity AS PERMISSIVE FOR ALL TO zeokeel_app_crm_rw
  USING (
        'rol_admin' = ANY (coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[])
     OR owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid
     OR dept_id = ANY (coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[])
  ) WITH CHECK (true);
INSERT INTO app_crm.opportunity (id, owner_id, dept_id) VALUES
  (1, '`+u1+`', NULL), (2, '`+u2+`', NULL), (3, '`+u2+`', '`+dept1+`');`)
		return err
	})
	if err != nil {
		t.Fatalf("owner 在 FORCE RLS 下建表写入（BYPASSRLS）: %v", err)
	}

	ids := func(t *testing.T, opts TxOptions) []int {
		t.Helper()
		var out []int
		err := InTx(ctx, rt, opts, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM app_crm.opportunity ORDER BY id`)
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, pgx.RowTo[int])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("SET ROLE rw 后 RLS 生效", func(t *testing.T) {
		if got := ids(t, TxOptions{Role: n.RWRole, Session: Session{UserID: u1, RoleIDs: []string{"rol_member"}, DeptIDs: []string{}}}); !slices.Equal(got, []int{1}) {
			t.Fatalf("u1 可见 = %v", got)
		}
		if got := ids(t, TxOptions{Role: n.RWRole, Session: Session{UserID: u1, DeptIDs: []string{dept1}}}); !slices.Equal(got, []int{1, 3}) {
			t.Fatalf("u1 + 部门可见 = %v", got)
		}
		if got := ids(t, TxOptions{Role: n.RWRole}); len(got) != 0 {
			t.Fatalf("未设置会话变量时应拒绝（不报错）: %v", got)
		}
		if got := ids(t, TxOptions{Role: n.RWRole, Session: SystemSession("r")}); !slices.Equal(got, []int{1, 2, 3}) {
			t.Fatalf("系统上下文应可见全部: %v", got)
		}
	})

	t.Run("会话变量为 PG 数组", func(t *testing.T) {
		err := InTx(ctx, rt, TxOptions{Role: n.RWRole, Session: Session{UserID: u1, RoleIDs: []string{"rol_admin", "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6"}, DeptIDs: []string{dept1}, RequestID: "q"}},
			func(ctx context.Context, tx pgx.Tx) error {
				var roles, depts []string
				var req string
				err := tx.QueryRow(ctx, `SELECT current_setting('zeokeel.role_ids')::text[], current_setting('zeokeel.dept_ids')::uuid[]::text[], current_setting('zeokeel.request_id')`).Scan(&roles, &depts, &req)
				if err != nil {
					return err
				}
				if !slices.Equal(roles, []string{"rol_admin", "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6"}) || !slices.Equal(depts, []string{dept1}) || req != "q" {
					t.Errorf("会话变量 = %v %v %s", roles, depts, req)
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("FORCE RLS 下 owner 与 migrator 的 BYPASSRLS", func(t *testing.T) {
		for _, role := range []string{n.OwnerRole, n.MigratorRole} {
			var c int
			err := MigratorTx(ctx, mig, MigratorTxOptions{Role: role}, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT count(*) FROM app_crm.opportunity`).Scan(&c)
			})
			if err != nil || c != 3 {
				t.Fatalf("%s 在 row_security=off 下应读全部行: %d %v", role, c, err)
			}
		}
		// rw 没有 BYPASSRLS：row_security=off 时查询直接报错而不是静默少行
		err := InTx(ctx, rt, TxOptions{Role: n.RWRole, Session: Session{UserID: u1}}, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL row_security = off`); err != nil {
				return err
			}
			var c int
			return tx.QueryRow(ctx, `SELECT count(*) FROM app_crm.opportunity`).Scan(&c)
		})
		if err == nil || !strings.Contains(err.Error(), "row-level security") {
			t.Fatalf("rw 关闭 row_security 应报错, got %v", err)
		}
	})

	t.Run("rw 的平台授权", func(t *testing.T) {
		err := InTx(ctx, rt, TxOptions{Role: n.RWRole, Session: SystemSession("r")}, func(ctx context.Context, tx pgx.Tx) error {
			for _, tb := range []string{"user_closure", "department_closure", "user_department", "group_member", "quota_usage"} {
				if _, err := tx.Exec(ctx, "SELECT 1 FROM platform."+tb+" LIMIT 1"); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_at)
VALUES ('0193b2c4-0000-7000-8000-0000000000f1', 'outbox', 'outbox.deliver', 'crm', '{}', now(), 'queued', 'k1', now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running') DO NOTHING`)
			if err != nil {
				return err
			}
			var s string
			return tx.QueryRow(ctx, `SELECT status FROM platform.job WHERE unique_key = 'k1'`).Scan(&s)
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, sql := range []string{`SELECT payload FROM platform.job`, `SELECT 1 FROM platform.users`, `SELECT 1 FROM platform.setting`} {
			err := InTx(ctx, rt, TxOptions{Role: n.RWRole}, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, sql)
				return err
			})
			if err == nil {
				t.Errorf("rw 不应能执行 %s", sql)
			}
		}
	})

	t.Run("round_half_even", func(t *testing.T) {
		err := InTx(ctx, rt, TxOptions{Role: n.RWRole}, func(ctx context.Context, tx pgx.Tx) error {
			var a, b, c, e string
			err := tx.QueryRow(ctx, `SELECT app_crm_sys.round_half_even(2.5, 0)::text, app_crm_sys.round_half_even(3.5, 0)::text,
  app_crm_sys.round_half_even(-2.5, 0)::text, app_crm_sys.round_half_even(1.235, 2)::text`).Scan(&a, &b, &c, &e)
			if err != nil {
				return err
			}
			if a != "2" || b != "4" || c != "-2" || e != "1.24" {
				t.Errorf("银行家舍入 = %s %s %s %s", a, b, c, e)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		err = InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `SELECT app_crm_sys.round_half_even(1, 0)`)
			return err
		})
		if err == nil {
			t.Fatal("PUBLIC 不应有 EXECUTE")
		}
	})

	t.Run("独占连接会话级设置并重置", func(t *testing.T) {
		single := singleConnPool(t, d.migratorDSN)
		err := WithExclusiveConn(ctx, single, ExclusiveConnOptions{Role: n.OwnerRole, LockTimeout: 200 * time.Millisecond, StatementTimeout: time.Minute},
			func(ctx context.Context, conn *pgx.Conn) error {
				_, err := conn.Exec(ctx, `CREATE INDEX CONCURRENTLY ix_opp_owner ON app_crm.opportunity (owner_id)`)
				return err
			})
		if err != nil {
			t.Fatal(err)
		}
		var user, rs, lt string
		_ = single.QueryRow(ctx, `SELECT current_user, current_setting('row_security'), current_setting('lock_timeout')`).Scan(&user, &rs, &lt)
		if user != RoleMigrator || rs != "on" || lt != "0" {
			t.Fatalf("归还前应 RESET ALL; RESET ROLE: user=%s row_security=%s lock_timeout=%s", user, rs, lt)
		}
	})
}

func TestAppProvisionBIAndDelete(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	mig := newPool(t, d.migratorDSN)
	provisionApp(t, mig, "crm")
	provisionApp(t, mig, "crm") // 可续跑
	n, _ := AppNamesFor("crm")
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)

	t.Run("角色属性与 schema", func(t *testing.T) {
		for role, bypass := range map[string]bool{n.OwnerRole: true, n.MigratorRole: true, n.RWRole: false, n.BIRole: false} {
			var login, b bool
			if err := sdb.QueryRow(ctx, `SELECT rolcanlogin, rolbypassrls FROM pg_roles WHERE rolname = $1`, role).Scan(&login, &b); err != nil {
				t.Fatalf("%s: %v", role, err)
			}
			if login || b != bypass {
				t.Errorf("%s: login=%v bypassrls=%v", role, login, b)
			}
		}
		schemas := queryStrings(t, sdb, `SELECT nspname::text FROM pg_namespace WHERE nspname LIKE 'app\_crm%' AND nspowner = 'zeokeel_app_crm_owner'::regrole ORDER BY 1`)
		if !slices.Equal(schemas, []string{"app_crm", "app_crm_sys", "app_crm_trash"}) {
			t.Fatalf("schemas = %v", schemas)
		}
		var rwUsage, rwTrash, migCreate bool
		_ = sdb.QueryRow(ctx, `SELECT has_schema_privilege('zeokeel_app_crm_rw', 'app_crm_sys', 'USAGE'),
  has_schema_privilege('zeokeel_app_crm_rw', 'app_crm_trash', 'USAGE'), has_schema_privilege('zeokeel_app_crm_migrator', 'app_crm_sys', 'CREATE')`).
			Scan(&rwUsage, &rwTrash, &migCreate)
		if !rwUsage || rwTrash || !migCreate {
			t.Fatalf("schema 授权错误: rw sys=%v rw trash=%v mig create=%v", rwUsage, rwTrash, migCreate)
		}
	})

	t.Run("默认权限：app_<key> 新表自动授予 rw", func(t *testing.T) {
		err := MigratorTx(ctx, mig, MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `CREATE TABLE app_crm.lead (id int PRIMARY KEY); CREATE TABLE app_crm_sys.counter (k text PRIMARY KEY);
CREATE VIEW app_crm.v_dummy AS SELECT 1 AS x`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		var rwLead, migLead, rwSys, migSys bool
		_ = sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_app_crm_rw', 'app_crm.lead', 'DELETE'),
  has_table_privilege('zeokeel_app_crm_migrator', 'app_crm.lead', 'UPDATE'),
  has_table_privilege('zeokeel_app_crm_rw', 'app_crm_sys.counter', 'SELECT'),
  has_table_privilege('zeokeel_app_crm_migrator', 'app_crm_sys.counter', 'INSERT')`).Scan(&rwLead, &migLead, &rwSys, &migSys)
		if !rwLead || !migLead || rwSys || !migSys {
			t.Fatalf("默认权限错误: rwLead=%v migLead=%v rwSys=%v migSys=%v", rwLead, migLead, rwSys, migSys)
		}
	})

	t.Run("BI", func(t *testing.T) {
		err := MigratorTx(ctx, mig, MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			if err := EnableAppBI(ctx, tx, "crm"); err != nil {
				return err
			}
			var user string
			_ = tx.QueryRow(ctx, `SELECT current_user`).Scan(&user)
			if user != RoleMigrator {
				t.Errorf("EnableAppBI 结束后应恢复为 migrator, got %s", user)
			}
			_, err := tx.Exec(ctx, `SET LOCAL ROLE zeokeel_app_crm_owner;
CREATE VIEW app_crm_bi.lead AS SELECT id FROM app_crm.lead;
GRANT SELECT ON app_crm_bi.lead TO zeokeel_app_crm_bi;
INSERT INTO app_crm.lead VALUES (1), (2);`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		var limit int
		_ = sdb.QueryRow(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname = 'zeokeel_bi_crm'`).Scan(&limit)
		if limit != 5 {
			t.Fatalf("BI 登录角色连接上限 = %d", limit)
		}
		if err := SetBILoginPassword(ctx, mig, "crm", "bi-secret-pw"); err != nil {
			t.Fatal(err)
		}
		bi := mustConnect(t, withUser(t, d.superDSN, n.BILogin, "bi-secret-pw", d.db))
		defer bi.Close(ctx)
		var c int
		if err := bi.QueryRow(ctx, `SELECT count(*) FROM app_crm_bi.lead`).Scan(&c); err != nil || c != 2 {
			t.Fatalf("BI 读取视图: %d %v", c, err)
		}
		if _, err := bi.Exec(ctx, `SELECT 1 FROM app_crm.lead`); err == nil {
			t.Fatal("BI 不能读取业务表")
		}
	})

	t.Run("删除", func(t *testing.T) {
		for i := 0; i < 2; i++ { // 每步可重复执行
			if err := DisableBILogin(ctx, mig, "crm"); err != nil {
				t.Fatal(err)
			}
			if err := RevokeAppRuntime(ctx, mig, "crm"); err != nil {
				t.Fatal(err)
			}
			if err := DropAppSchemas(ctx, mig, "crm"); err != nil {
				t.Fatal(err)
			}
			if err := DropAppRoles(ctx, mig, "crm"); err != nil {
				t.Fatal(err)
			}
		}
		left := queryStrings(t, sdb, `SELECT rolname::text FROM pg_roles WHERE rolname LIKE '%crm%' UNION ALL SELECT nspname::text FROM pg_namespace WHERE nspname LIKE 'app\_crm%'`)
		if len(left) != 0 {
			t.Fatalf("删除后残留: %v", left)
		}
	})
}
