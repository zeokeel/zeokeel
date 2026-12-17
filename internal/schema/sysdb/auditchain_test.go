package sysdb_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestAuditChain：建系统表时启用应用审计哈希链（第 10.8.1 节）；EnsureAuditChain 为已存在的应用补建（upgrade 使用）。
func TestAuditChain(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	key := names.Schema[len("app_"):]
	chain, err := store.AppAuditChain(key)
	if err != nil {
		t.Fatal(err)
	}
	appendAndVerify := func(wantSeq int64) {
		t.Helper()
		err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			l, err := store.AppendAudit(ctx, tx, chain, store.AuditEntry{ID: uuid.Must(uuid.NewV7()), At: time.Now(), CapabilityID: key + ".x.create", Outcome: "ok"})
			if err == nil && l.Seq != wantSeq {
				t.Errorf("seq = %d, want %d", l.Seq, wantSeq)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			r, err := store.VerifyAuditChain(ctx, tx, chain, store.VerifyOptions{})
			if err == nil && (!r.Enabled || !r.OK() || r.HeadSeq != wantSeq) {
				t.Errorf("校验: %+v", r)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendAndVerify(1)

	// 模拟启用哈希链之前创建的应用：去掉链头表与链列后补建。
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.audit_chain; ALTER TABLE `+names.SysSchema+`.audit DROP COLUMN chain_seq, DROP COLUMN prev_hash, DROP COLUMN hash`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // 可重复执行
		err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.EnsureAuditChain(ctx, tx, key)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendAndVerify(1)
}
