package store

import (
	"context"
	"errors"
	"fmt"
)

// SQL 工具登录角色 zeokeel_sql_<key>（第 4.2.1、4.2.4 节，第 10.4.5 节；P2）。
// 以下函数在迁移器连接池（zeokeel_migrator，具有 CREATEROLE 与应用角色的 ADMIN OPTION）上执行。

// EnsureSQLLogin 创建 zeokeel_sql_<key>（不存在时：LOGIN IN ROLE zeokeel_app_<key>_bi，成员关系 INHERIT TRUE），
// 并设置密码（SCRAM-SHA-256 校验串，明文不出现在 SQL 中）与角色级 default_transaction_read_only = on。
// 可重复执行：角色已存在时只重设密码与角色级设置。要求应用的功能角色已创建。
func EnsureSQLLogin(ctx context.Context, q DBTX, key, password string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if n.Env.IsTest() {
		return ErrNoBIInTestEnv
	}
	if password == "" {
		return errors.New("SQL 工具登录角色的密码不能为空")
	}
	pw, err := passwordClause(password)
	if err != nil {
		return err
	}
	ok, err := roleExists(ctx, q, n.SQLLogin)
	if err != nil {
		return err
	}
	role := ident(n.SQLLogin)
	var stmts []string
	if !ok {
		stmts = append(stmts, fmt.Sprintf("CREATE ROLE %s LOGIN IN ROLE %s", role, ident(n.BIRole)))
	}
	stmts = append(stmts, "ALTER ROLE "+role+" SET default_transaction_read_only = on")
	if err := execAll(ctx, q, stmts); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, "ALTER ROLE "+role+" "+pw); err != nil {
		return fmt.Errorf("设置 SQL 工具登录密码: %w", err) // 不用 execAll：错误中不得带出语句（含校验串）
	}
	return nil
}

// DropSQLLogin 删除 zeokeel_sql_<key>（不存在时跳过）。
func DropSQLLogin(ctx context.Context, q DBTX, key string) error {
	n, err := AppNamesFor(key)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, "DROP ROLE IF EXISTS "+ident(n.SQLLogin)); err != nil {
		return fmt.Errorf("删除 SQL 工具登录角色: %w", err)
	}
	return nil
}
