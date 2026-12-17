package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// 应用存储的创建与删除（第 4.2.4、6.18、6.19 节）。以下函数在迁移器连接池（zeokeel_migrator）上执行，
// 每一步都可重复执行（目标已存在 / 不存在时跳过），供 app.provision / app.delete 任务续跑。

// ErrNoBIInTestEnv 表示测试环境不提供 BI 视图与 SQL 工具（第 6.20.1 节）。
var ErrNoBIInTestEnv = errors.New("测试环境不提供 BI 视图与 SQL 工具")

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// sharedACLLock 是共享对象授权的事务级咨询锁键（ADR-033）。各应用 / 环境的存储创建与删除都会 GRANT / REVOKE
// 同一批共享对象（platform schema 与平台表的 ACL、zeokeel_runtime / zeokeel_migrator 的成员关系）；PG 对同一对象
// 的并发 ACL 更新直接报 "tuple concurrently updated"（XX000）而不是等待。持有该锁的事务只做少量目录更新，串行化代价可忽略。
const sharedACLLock = "zeokeel:shared-acl"

// lockSharedACL 在当前事务中取得共享对象授权锁（事务结束时释放）。
func lockSharedACL(ctx context.Context, q DBTX) error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, sharedACLLock); err != nil {
		return fmt.Errorf("获取共享授权锁: %w", err)
	}
	return nil
}

// withSharedACL 在持有共享对象授权锁的事务中执行 fn：q 能开启事务时开启一个新事务，否则 q 本身就是调用方的事务。
func withSharedACL(ctx context.Context, q DBTX, fn func(ctx context.Context, q DBTX) error) error {
	if b, ok := q.(Beginner); ok {
		return runTx(ctx, b, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
			if err := lockSharedACL(ctx, tx); err != nil {
				return err
			}
			return fn(ctx, tx)
		})
	}
	if err := lockSharedACL(ctx, q); err != nil {
		return err
	}
	return fn(ctx, q)
}

func roleExists(ctx context.Context, q DBTX, role string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查角色 %s: %w", role, err)
	}
	return ok, nil
}

func schemaExists(ctx context.Context, q DBTX, schema string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, schema).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查 schema %s: %w", schema, err)
	}
	return ok, nil
}

// CreateAppRoles 执行第 6.19.1 节第 1 步：创建四个功能角色并授予成员关系。
func CreateAppRoles(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if err := withSharedACL(ctx, q, func(ctx context.Context, q DBTX) error { return createAppRoles(ctx, q, n) }); err != nil {
		return err
	}
	// 成员关系提交之后再单独提交一次角色目录更新（ADR-034）：其他会话缓存的 "当前用户是哪些角色的成员" 在计算期间
	// 若恰好与上面的提交交错，可能缓存了不含新成员关系的结果，直到下一次角色目录失效才重算（表现为偶发
	// "must be able to SET ROLE" / "permission denied to set role"）。ALTER ROLE 广播角色目录失效，使所有会话在
	// 成员关系已可见之后重算。
	// 任一角色的目录更新都会使各会话丢弃整个成员关系缓存，一条即可。
	return execAll(ctx, q, []string{"ALTER ROLE " + ident(n.RWRole) + " NOLOGIN"})
}

func createAppRoles(ctx context.Context, q DBTX, n AppNames) error {
	roles := []struct{ name, attrs string }{
		{n.OwnerRole, "NOLOGIN BYPASSRLS"},
		{n.MigratorRole, "NOLOGIN BYPASSRLS"},
		{n.RWRole, "NOLOGIN"},
		{n.BIRole, "NOLOGIN"},
	}
	for _, r := range roles {
		if r.name == "" { // 测试环境没有 BI 角色（第 6.20.1 节）
			continue
		}
		ok, err := roleExists(ctx, q, r.name)
		if err != nil {
			return err
		}
		if !ok {
			if _, err := q.Exec(ctx, "CREATE ROLE "+ident(r.name)+" "+r.attrs); err != nil {
				return fmt.Errorf("创建角色 %s: %w", r.name, err)
			}
		}
	}
	stmts := []string{
		fmt.Sprintf("GRANT %s, %s TO %s WITH INHERIT FALSE, SET TRUE", ident(n.OwnerRole), ident(n.MigratorRole), RoleMigrator),
		fmt.Sprintf("GRANT %s TO %s WITH INHERIT FALSE, SET TRUE", ident(n.RWRole), RoleRuntime),
	}
	return execAll(ctx, q, stmts)
}

// CreateAppSchemas 执行第 6.19.1 节第 2 步：创建 app_<key>、app_<key>_sys、app_<key>_trash。
func CreateAppSchemas(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	for _, s := range []string{n.Schema, n.SysSchema, n.TrashSchema} {
		if _, err := q.Exec(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s", ident(s), ident(n.OwnerRole))); err != nil {
			return fmt.Errorf("创建 schema %s: %w", s, err)
		}
	}
	return nil
}

// GrantAppPrivileges 执行第 6.19.1 节第 3 步（一个事务），产生且只产生第 4.2.4 节表中的授权。
func GrantAppPrivileges(ctx context.Context, db Beginner, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	s, sys, trash := ident(n.Schema), ident(n.SysSchema), ident(n.TrashSchema)
	owner, mig, rw := ident(n.OwnerRole), ident(n.MigratorRole), ident(n.RWRole)
	stmts := []string{
		"SET LOCAL ROLE " + owner,
		fmt.Sprintf("GRANT USAGE ON SCHEMA %s, %s TO %s", s, sys, rw),
		fmt.Sprintf("GRANT USAGE ON SCHEMA %s, %s, %s TO %s", s, sys, trash, mig),
		fmt.Sprintf("GRANT CREATE ON SCHEMA %s TO %s", sys, mig),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s, %s", s, rw, mig),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES IN SCHEMA %s, %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s", sys, trash, mig),
		"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
		"SET LOCAL ROLE " + mig,
		"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
		"SET LOCAL ROLE " + RolePlatformOwner,
		fmt.Sprintf("GRANT USAGE ON SCHEMA platform TO %s, %s", rw, owner),
		fmt.Sprintf("GRANT SELECT ON platform.user_closure, platform.department_closure, platform.user_department, platform.group_member TO %s", rw),
		// 行范围 company 的 RLS 子查询读取公司标记（ADR-095）
		fmt.Sprintf("GRANT SELECT (id, is_company) ON platform.department TO %s", rw),
		fmt.Sprintf("GRANT INSERT, SELECT (unique_key, status) ON platform.job TO %s", rw),
		fmt.Sprintf("GRANT SELECT, INSERT, UPDATE ON platform.quota_usage TO %s", rw),
	}
	return runTx(ctx, db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockSharedACL(ctx, tx); err != nil {
			return err
		}
		return execAll(ctx, tx, stmts)
	})
}

// CreateRoundHalfEven 创建 app_<key>_sys.round_half_even（第 6.19.1 节第 4 步）。
// tx 由迁移引擎提供（与系统表同一事务）；函数内 SET LOCAL ROLE 为应用 owner，之后保持该角色。
func CreateRoundHalfEven(ctx context.Context, tx pgx.Tx, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到 %s: %w", n.OwnerRole, err)
	}
	fn := ident(n.SysSchema) + ".round_half_even"
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regprocedure($1) IS NOT NULL`, n.SysSchema+".round_half_even(numeric,integer)").Scan(&exists); err != nil {
		return fmt.Errorf("检查 round_half_even: %w", err)
	}
	if exists {
		return nil
	}
	stmts := []string{
		"CREATE FUNCTION " + fn + `(x numeric, n int) RETURNS numeric
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE
           WHEN abs(x * power(10::numeric, n) - trunc(x * power(10::numeric, n))) = 0.5
             THEN round((trunc(x * power(10::numeric, n))
                         + CASE WHEN trunc(x * power(10::numeric, n)) % 2 = 0 THEN 0 ELSE sign(x) END)
                        / power(10::numeric, n), greatest(n, 0))
           ELSE round(x, n)
         END
$$`,
		"REVOKE ALL ON FUNCTION " + fn + "(numeric, int) FROM PUBLIC",
		fmt.Sprintf("GRANT EXECUTE ON FUNCTION %s(numeric, int) TO %s, %s", fn, ident(n.RWRole), ident(n.MigratorRole)),
	}
	return execAll(ctx, tx, stmts)
}

// EnableAppBI 首次开启 BI（第 6.18 节）：在 tx（switch 事务）中以 zeokeel_migrator 建 schema app_<key>_bi 与登录角色
// zeokeel_bi_<key>（CONNECTION LIMIT 5，无密码），再以 owner 授予 bi 角色 USAGE。结束时恢复为 zeokeel_migrator。
func EnableAppBI(ctx context.Context, tx pgx.Tx, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if n.Env.IsTest() {
		return ErrNoBIInTestEnv
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE NONE"); err != nil {
		return fmt.Errorf("恢复会话角色: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s", ident(n.BISchema), ident(n.OwnerRole))); err != nil {
		return fmt.Errorf("创建 schema %s: %w", n.BISchema, err)
	}
	ok, err := roleExists(ctx, tx, n.BILogin)
	if err != nil {
		return err
	}
	if !ok {
		if _, err := tx.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN CONNECTION LIMIT 5 IN ROLE %s", ident(n.BILogin), ident(n.BIRole))); err != nil {
			return fmt.Errorf("创建 BI 登录角色: %w", err)
		}
	}
	return execAll(ctx, tx, []string{
		"SET LOCAL ROLE " + ident(n.OwnerRole),
		fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", ident(n.BISchema), ident(n.BIRole)),
		"SET LOCAL ROLE NONE",
	})
}

// SetBILoginPassword 设置 zeokeel_bi_<key> 的密码（<app>.bi.credentials.reset，迁移器连接池）。明文不出现在 SQL 中。
func SetBILoginPassword(ctx context.Context, q DBTX, key, password string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if n.Env.IsTest() {
		return ErrNoBIInTestEnv
	}
	pw, err := passwordClause(password)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, "ALTER ROLE "+ident(n.BILogin)+" "+pw); err != nil {
		return fmt.Errorf("设置 BI 登录密码: %w", err)
	}
	return nil
}

// DisableBILogin 执行第 6.19.2 节第 1 步中的 ALTER ROLE zeokeel_bi_<key> NOLOGIN（如存在）。
func DisableBILogin(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	for _, r := range []string{n.BILogin, n.SQLLogin} {
		ok, err := roleExists(ctx, q, r)
		if err != nil {
			return err
		}
		if ok {
			if _, err := q.Exec(ctx, "ALTER ROLE "+ident(r)+" NOLOGIN"); err != nil {
				return fmt.Errorf("停用登录角色 %s: %w", r, err)
			}
		}
	}
	return nil
}

// RevokeAppRuntime 执行第 6.19.2 节第 4 步：REVOKE zeokeel_app_<key>_rw FROM zeokeel_runtime。
func RevokeAppRuntime(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	return withSharedACL(ctx, q, func(ctx context.Context, q DBTX) error {
		ok, err := roleExists(ctx, q, n.RWRole)
		if err != nil || !ok {
			return err
		}
		if _, err := q.Exec(ctx, "REVOKE "+ident(n.RWRole)+" FROM "+RoleRuntime); err != nil {
			return fmt.Errorf("撤销运行时成员关系: %w", err)
		}
		return nil
	})
}

// DropAppSchemas 执行第 6.19.2 节第 5 步：每个 schema 一个事务（owner、lock_timeout 200ms）DROP … CASCADE，
// 然后撤销平台授权并以 migrator、owner 各自 DROP OWNED BY 清除默认权限。
func DropAppSchemas(ctx context.Context, db Beginner, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	var ownerOK, migOK, rwOK bool
	err = runTx(ctx, db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if ownerOK, err = roleExists(ctx, tx, n.OwnerRole); err != nil {
			return err
		}
		if migOK, err = roleExists(ctx, tx, n.MigratorRole); err != nil {
			return err
		}
		rwOK, err = roleExists(ctx, tx, n.RWRole)
		return err
	})
	if err != nil {
		return err
	}
	if !ownerOK { // 角色未创建，schema 也不可能存在
		return nil
	}
	for _, s := range []string{n.BISchema, n.TrashSchema, n.Schema, n.SysSchema} {
		if s == "" { // 测试环境没有 BI schema
			continue
		}
		err := MigratorTx(ctx, db, MigratorTxOptions{Role: n.OwnerRole, LockTimeout: 200 * time.Millisecond},
			func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+ident(s)+" CASCADE")
				return err
			})
		if err != nil {
			return fmt.Errorf("删除 schema %s: %w", s, err)
		}
	}
	return runTx(ctx, db, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockSharedACL(ctx, tx); err != nil {
			return err
		}
		stmts := []string{"SET LOCAL ROLE " + RolePlatformOwner}
		if rwOK {
			stmts = append(stmts,
				"REVOKE ALL ON ALL TABLES IN SCHEMA platform FROM "+ident(n.RWRole),
				"REVOKE ALL ON SCHEMA platform FROM "+ident(n.RWRole)+", "+ident(n.OwnerRole))
		} else {
			stmts = append(stmts, "REVOKE ALL ON SCHEMA platform FROM "+ident(n.OwnerRole))
		}
		if migOK {
			stmts = append(stmts, "SET LOCAL ROLE "+ident(n.MigratorRole), "DROP OWNED BY "+ident(n.MigratorRole))
		}
		stmts = append(stmts, "SET LOCAL ROLE "+ident(n.OwnerRole), "DROP OWNED BY "+ident(n.OwnerRole))
		return execAll(ctx, tx, stmts)
	})
}

// DropAppRoles 执行第 6.19.2 节第 6 步：删除登录角色与四个功能角色。
func DropAppRoles(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	var logins, funcs []string
	for _, r := range []string{n.BILogin, n.SQLLogin} {
		if r != "" {
			logins = append(logins, ident(r))
		}
	}
	for _, r := range []string{n.BIRole, n.RWRole, n.MigratorRole, n.OwnerRole} {
		if r != "" { // 测试环境没有 BI 角色与登录角色
			funcs = append(funcs, ident(r))
		}
	}
	var stmts []string
	if len(logins) > 0 {
		stmts = append(stmts, "DROP ROLE IF EXISTS "+strings.Join(logins, ", "))
	}
	stmts = append(stmts, "DROP ROLE IF EXISTS "+strings.Join(funcs, ", "))
	return withSharedACL(ctx, q, func(ctx context.Context, q DBTX) error { return execAll(ctx, q, stmts) })
}

func execAll(ctx context.Context, q DBTX, stmts []string) error {
	for _, s := range stmts {
		if _, err := q.Exec(ctx, s); err != nil {
			return fmt.Errorf("执行 %q: %w", firstLine(s), err)
		}
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
