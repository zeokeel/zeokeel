package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestSQLLogin(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	d := newDeployment(t)
	ctx := context.Background()
	mig := newPool(t, d.migratorDSN)
	provisionApp(t, mig, "crm")
	if err := pgx.BeginFunc(ctx, mig, func(tx pgx.Tx) error { return EnableAppBI(ctx, tx, "crm") }); err != nil {
		t.Fatalf("EnableAppBI: %v", err)
	}

	if err := EnsureSQLLogin(ctx, mig, "crm", "sql-pw-1"); err != nil {
		t.Fatalf("EnsureSQLLogin: %v", err)
	}
	super := mustConnect(t, d.superDSN)
	defer super.Close(ctx)
	var login, inherit, set bool
	if err := super.QueryRow(ctx, `SELECT r.rolcanlogin, m.inherit_option, m.set_option
		FROM pg_roles r JOIN pg_auth_members m ON m.member = r.oid
		WHERE r.rolname = 'zeokeel_sql_crm' AND m.roleid = 'zeokeel_app_crm_bi'::regrole`).Scan(&login, &inherit, &set); err != nil {
		t.Fatalf("查询角色: %v", err)
	}
	if !login || !inherit {
		t.Fatalf("zeokeel_sql_crm 应为 LOGIN 且以 INHERIT TRUE 成员于 zeokeel_app_crm_bi：login=%v inherit=%v", login, inherit)
	}
	if got := queryStrings(t, super, `SELECT r.rolname FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid
		WHERE m.member = 'zeokeel_sql_crm'::regrole AND r.rolname <> 'zeokeel_migrator'`); len(got) != 1 || got[0] != "zeokeel_app_crm_bi" {
		t.Fatalf("zeokeel_sql_crm 只能是 zeokeel_app_crm_bi 的成员：%v", got)
	}
	cfg := queryStrings(t, super, `SELECT unnest(setconfig) FROM pg_db_role_setting WHERE setrole = 'zeokeel_sql_crm'::regrole`)
	if len(cfg) != 1 || cfg[0] != "default_transaction_read_only=on" {
		t.Fatalf("角色级设置 = %v", cfg)
	}

	dsn := func(pw string) string { return withUser(t, d.superDSN, "zeokeel_sql_crm", pw, d.db) }
	c1, err := pgx.Connect(ctx, dsn("sql-pw-1"))
	if err != nil {
		t.Fatalf("用密码 1 登录: %v", err)
	}
	var ro string
	if err := c1.QueryRow(ctx, `SHOW transaction_read_only`).Scan(&ro); err != nil || ro != "on" {
		t.Fatalf("默认事务应只读：%q %v", ro, err)
	}
	_ = c1.Close(ctx)

	// 幂等：再次执行只重设密码。
	if err := EnsureSQLLogin(ctx, mig, "crm", "sql-pw-2"); err != nil {
		t.Fatalf("再次 EnsureSQLLogin: %v", err)
	}
	if c, err := pgx.Connect(ctx, dsn("sql-pw-1")); err == nil {
		_ = c.Close(ctx)
		t.Fatal("旧密码应失效")
	}
	c2, err := pgx.Connect(ctx, dsn("sql-pw-2"))
	if err != nil {
		t.Fatalf("用新密码登录: %v", err)
	}
	_ = c2.Close(ctx)

	if err := DropSQLLogin(ctx, mig, "crm"); err != nil {
		t.Fatalf("DropSQLLogin: %v", err)
	}
	if got := queryStrings(t, super, `SELECT rolname FROM pg_roles WHERE rolname = 'zeokeel_sql_crm'`); len(got) != 0 {
		t.Fatal("角色应已删除")
	}
	if err := DropSQLLogin(ctx, mig, "crm"); err != nil {
		t.Fatalf("重复 DropSQLLogin 应成功: %v", err)
	}
}

func TestSQLLoginRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	if err := EnsureSQLLogin(ctx, nil, "Bad", "pw"); err == nil {
		t.Error("非法应用 key 应当失败")
	}
	if err := EnsureSQLLogin(ctx, nil, "crm", ""); err == nil {
		t.Error("空密码应当失败")
	}
	if err := DropSQLLogin(ctx, nil, "Bad"); err == nil {
		t.Error("非法应用 key 应当失败")
	}
}
