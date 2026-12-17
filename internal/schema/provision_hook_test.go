package schema_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 13.3 节：app.provision 建系统表之后调用 AfterSystemTables（cmd/zeokeel 注入 semantic.EnsureTable），早于首次发布。
func TestProvision_AfterSystemTablesHook(t *testing.T) {
	var calls []string
	var sysExisted bool
	e, svc := newService(t, func(d *schema.Deps) {
		d.AfterSystemTables = func(ctx context.Context, key string) error {
			calls = append(calls, key)
			n, _ := store.AppNamesFor(key)
			return store.MigratorTx(ctx, d.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
WHERE s.nspname = $1 AND c.relname = 'current_state')`, n.SysSchema).Scan(&sysExisted)
			})
		}
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, e, creator)
	if err := svc.Provision(ctx, key, creator, ""); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != key || !sysExisted {
		t.Fatalf("钩子调用 = %v，系统表已存在 = %v", calls, sysExisted)
	}
}

// 钩子出错时 Provision 失败（任务重试时从头续跑），应用不启用。
func TestProvision_AfterSystemTablesError(t *testing.T) {
	e, svc := newService(t, func(d *schema.Deps) {
		d.AfterSystemTables = func(context.Context, string) error { return errors.New("boom") }
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, e, creator)
	err := svc.Provision(ctx, key, creator, "")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	var status string
	_ = store.InTx(ctx, e.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM platform.app WHERE key = $1`, key).Scan(&status)
	})
	if status != "provisioning" {
		t.Fatalf("状态 = %s", status)
	}
}
