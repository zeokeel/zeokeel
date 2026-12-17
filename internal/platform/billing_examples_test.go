package platform

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// seedBillingExamples 为计费能力示例准备一个固定的用户账户；重复运行时重置预算与用量（契约测试可重复运行）。
func (e *testEnv) seedBillingExamples(t *testing.T) {
	t.Helper()
	uid := exAdminUser
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.billing_account
(id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, 'user', $2, '2026-12-01', 1000, 0, 0, now())
ON CONFLICT (id) DO UPDATE SET budget = EXCLUDED.budget, used = 0, updated_at = now()`, billingExampleAccountID, uid)
		return err
	})
}
