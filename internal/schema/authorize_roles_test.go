package schema_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// dsl.* / migration.* / trash.* 的 Authorize（第 8.3.1 节）：应用负责人或应用开发者，按有效角色（直接、用户组、部门）判定；
// 业务管理员与业务角色被拒绝。
func TestStructureAuthorizeOwnerOrDeveloper(t *testing.T) {
	env, svc := newService(t)
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.Provision(ctx, key, creator, schema.ExampleTemplate(key)); err != nil {
		t.Fatal(err)
	}
	names, _ := store.AppNamesFor(key)
	dev, viaDept, biz, sales := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	dept := uuid.Must(uuid.NewV7())
	err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		for _, u := range []uuid.UUID{dev, viaDept, biz, sales} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $2, 'active', now(), now())`, u, "sa_"+u.String()[24:]); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, NULL, $2, 'active')`, dept, "dev_"+dept.String()[24:]); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, viaDept, dept)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, b := range []struct {
			role, typ string
			id        uuid.UUID
		}{{"rol_developer", "user", dev}, {"rol_developer", "department", dept}, {"rol_biz_admin", "user", biz}, {"rol_01JF8Z6X3T8ZK4MNT9Q2W7E430", "user", sales}} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+names.SysSchema+`.role_binding (role_id, subject_type, subject_id, include_sub_departments, created_by, created_at)
VALUES ($1, $2, $3, false, $4, now())`, b.role, b.typ, b.id, creator); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := svc.AppSpecs(key)[0].Authorize
	for _, u := range []uuid.UUID{creator, dev, viaDept} {
		if err := auth(ctx, &contract.Principal{UserID: u}, nil); err != nil {
			t.Errorf("%s 应被允许：%v", u, err)
		}
	}
	for _, u := range []uuid.UUID{biz, sales} {
		if err := auth(ctx, &contract.Principal{UserID: u}, nil); !isCode(err, contract.CodeForbidden) {
			t.Errorf("%s 应被拒绝：%v", u, err)
		}
	}
	if err := svc.AdminAuthorizer(key)(ctx, &contract.Principal{UserID: dev}, nil); err != nil {
		t.Errorf("测试版能力：开发者应被允许：%v", err)
	}
}
