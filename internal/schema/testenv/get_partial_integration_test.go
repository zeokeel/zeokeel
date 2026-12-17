package testenv_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 创建中（schema 已建、系统表尚未建）时 testenv.get 返回正常状态，不读取尚未建立的表（第 6.20.9 节）。
func TestGetWhileProvisioning(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	r := store.AppRef(f.key, contract.EnvTest)
	if err := store.CreateAppRoles(ctx, f.env.Migrator, r); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAppSchemas(ctx, f.env.Migrator, r); err != nil {
		t.Fatal(err)
	}
	if err := store.GrantAppPrivileges(ctx, f.env.Migrator, r); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{testenv.StatusProvisioning, testenv.StatusFailed} {
		err := store.InTx(ctx, f.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.app SET test_env_status = $2 WHERE key = $1`, f.key, s)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		info, err := f.mgr.Get(ctx, f.key)
		if err != nil {
			t.Fatalf("%s: get 出错：%v", s, err)
		}
		if info.Status != s || info.InSync || info.VersionNo != nil || info.Records == nil {
			t.Fatalf("%s: get = %+v", s, info)
		}
	}
}
