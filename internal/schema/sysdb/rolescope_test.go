package sysdb_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// M3（ADR-071）：role_binding 增加 scope_dept_id、scope_include_children；同一角色可按不同部门多次授予同一成员，
// 唯一性按 (role_id, subject_type, subject_id, scope_dept_id 视空为零值)。旧应用经 UpgradeSystemTables 补齐（可重复执行）。
func TestRoleBindingScope(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	tbl := names.SysSchema + ".role_binding"
	check := func() {
		t.Helper()
		var got []string
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			got = cols(t, tx, tbl)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{"scope_dept_id uuid", "scope_include_children boolean not null"} {
			if !slices.Contains(got, w) {
				t.Fatalf("role_binding 缺少列 %q：%v", w, got)
			}
		}
		u, d1, d2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
		ins := func(ctx context.Context, tx pgx.Tx, scope *uuid.UUID) error {
			_, err := tx.Exec(ctx, `INSERT INTO `+tbl+` (role_id, subject_type, subject_id, scope_dept_id, created_by, created_at)
VALUES ('rol_x', 'user', $1, $2, $3, now())`, u, scope, contract.SystemUserID)
			return err
		}
		err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			for _, s := range []*uuid.UUID{nil, &d1, &d2} {
				if err := ins(ctx, tx, s); err != nil {
					return fmt.Errorf("按部门授予 %v: %w", s, err)
				}
			}
			for _, s := range []*uuid.UUID{nil, &d1} {
				if _, err := tx.Exec(ctx, "SAVEPOINT s"); err != nil {
					return err
				}
				if err := ins(ctx, tx, s); err == nil {
					t.Errorf("重复授予（部门 %v）应被唯一约束拒绝", s)
				}
				if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT s"); err != nil {
					return err
				}
			}
			// bind 语句使用的冲突目标
			_, err := tx.Exec(ctx, `INSERT INTO `+tbl+` (role_id, subject_type, subject_id, scope_dept_id, created_by, created_at)
VALUES ('rol_x', 'user', $1, $2, $3, now())
ON CONFLICT (role_id, subject_type, subject_id, (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid))) DO NOTHING`, u, d1, contract.SystemUserID)
			if err != nil {
				return fmt.Errorf("ON CONFLICT 推断唯一索引: %w", err)
			}
			return fmt.Errorf("回滚")
		})
		if err == nil || err.Error() != "回滚" {
			t.Fatalf("rw 写 role_binding: %v", err)
		}
	}
	check()
	// 模拟旧应用：恢复旧结构后升级两次。
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP INDEX `+names.SysSchema+`.ux_role_binding;
ALTER TABLE `+tbl+` DROP COLUMN scope_dept_id, DROP COLUMN scope_include_children;
ALTER TABLE `+tbl+` ADD PRIMARY KEY (role_id, subject_type, subject_id)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, names.Ref)
		})
		if err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	check()
}
