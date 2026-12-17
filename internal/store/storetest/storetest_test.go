package storetest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

func TestSharedDeployment(t *testing.T) {
	a := New(t)
	b := New(t)
	if a != b {
		t.Fatal("同一进程应共用一个部署（平台角色是集群级对象）")
	}
	ctx := context.Background()
	err := store.InTx(ctx, a.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		u, err := store.GetUser(ctx, tx, a.AdminUserID)
		if err != nil {
			return err
		}
		if u.Username != "admin" {
			t.Errorf("管理员 = %+v", u)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	key := a.NewApp(t)
	n, _ := store.AppNamesFor(key)
	err = store.InTx(ctx, a.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		var s string
		return tx.QueryRow(ctx, `SELECT status FROM platform.job LIMIT 0`).Scan(&s)
	})
	if err != nil && err != pgx.ErrNoRows {
		t.Fatalf("新应用的 rw 角色应可用: %v", err)
	}
	if k2 := a.NewApp(t); k2 == key {
		t.Fatal("应用 key 应唯一")
	}
}
