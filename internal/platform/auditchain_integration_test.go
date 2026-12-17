package platform

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// TestPlatformAuditChained：平台能力的审计接入平台哈希链（第 10.8.1 节）。
func TestPlatformAuditChained(t *testing.T) {
	e := newTestEnv(t)
	e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("链"), "description": "x"})
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var chained bool
		if err := tx.QueryRow(ctx, `SELECT chain_seq IS NOT NULL AND hash IS NOT NULL FROM platform.audit
			WHERE capability_id = 'platform.group.create' ORDER BY at DESC LIMIT 1`).Scan(&chained); err != nil {
			return err
		}
		if !chained {
			t.Error("平台审计应接入哈希链")
		}
		r, err := store.VerifyAuditChain(ctx, tx, store.PlatformAuditChain(), store.VerifyOptions{})
		if err != nil {
			return err
		}
		if !r.OK() || r.HeadSeq == 0 {
			t.Errorf("平台链校验: %+v", r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
