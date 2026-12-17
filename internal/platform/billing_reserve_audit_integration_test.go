package platform

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// smallPoolDeps 让被测服务使用只有 maxConns 条连接的连接池（复现"持有事务再取第二条连接"的池自锁）。
func smallPoolDeps(t *testing.T, maxConns int32) func(*Deps) {
	t.Helper()
	env := storetest.New(t)
	c, err := pgxpool.ParseConfig(env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	c.MaxConns = maxConns
	c.ConnConfig.DefaultQueryExecMode = store.QueryExecModeFor(store.PoolRuntime)
	p, err := pgxpool.NewWithConfig(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return func(d *Deps) { d.DB = p; d.Roles = sqlAppRoles{p} }
}

// TestBillingReserveRejectionAuditAfterRollback（审计 2.1）：预扣被拒时不得在持有调用方事务（含组织账户行锁）的同时
// 再取第二条连接写审计。连接池只有 1 条连接时，拒绝也要立即返回 budget_exceeded，并且拒绝审计照常落库。
func TestBillingReserveRejectionAuditAfterRollback(t *testing.T) {
	m := billingUniqueMonth()
	now := m.AddDate(0, 0, 9).Add(10 * time.Hour)
	clock := func(d *Deps) { d.Now = func() time.Time { return now } }
	e := newTestEnv(t, clock)
	e.billingEnsureAuditPartitions(t, now)
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	orgID := e.billingDeploymentID(t)
	mStr := m.Format("2006-01-02")
	dept := e.seedBillingDept(t, uniq("rej1_d"))
	user := e.seedUser(t, uniq("rej1_u"))
	e.billingAddUserDept(t, user, dept)
	e.billingSeedAccount(t, "org", orgID, mStr, "100", "0", "0")
	e.billingSeedAccount(t, "department", dept, mStr, "100", "0", "0")
	e.billingSeedAccount(t, "user", user, mStr, "0.000001", "0", "0")
	model := uniq("rej1_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})

	small := newTestEnv(t, clock, smallPoolDeps(t, 1))
	req := uniq("req-pool")
	start := time.Now()
	_, err := small.svc.BillingReserveCall(context.Background(), BillingCallInput{
		UserID: user, Purpose: "personal", ModelID: model, PromptTokens: 1000, MaxTokens: 1000, RequestID: req,
	})
	elapsed := time.Since(start)
	ce := contract.AsError(err)
	if ce == nil || ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "user_month" {
		t.Fatalf("应返回用户月预算不足，得到 %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("单连接池下拒绝耗时 %s：审计仍在等待第二条连接", elapsed)
	}
	if n, _, _, _, _ := e.billingReserveAudit(t, req); n != 1 {
		t.Fatalf("拒绝审计条数 = %d，want 1", n)
	}
}
