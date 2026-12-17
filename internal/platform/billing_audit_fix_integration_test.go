package platform

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计 B2：上一账期仍有未结算用量（如月末最后一小时尚未超过回收阈值的预扣）时不得开启新账期/冻结 carry_over。
func TestBillingOpenPeriodWaitsForUnsettledUsage(t *testing.T) {
	m := billingUniqueMonth()
	prev := m.AddDate(0, -1, 0)
	now := m.AddDate(0, 0, 0).Add(10 * time.Minute)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingCarryOverLimit)
	e.billingSetCarryOverLimit(t, "50")
	orgID := e.billingDeploymentID(t)
	user := e.seedUser(t, uniq("b2_u"))
	e.billingSeedAccount(t, "org", orgID, prev.Format("2006-01-02"), "100", "20", "0")

	// 上一账期月末 23:50 的未结算预扣：月初维护时未超过 1h 回收阈值，但必须阻塞结转。
	at := prev.AddDate(0, 1, 0).Add(-10 * time.Minute)
	var usageID int64
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, purpose, model_id, input_tokens, output_tokens, cost, reserved, settled, currency, price_snapshot)
VALUES ($1, $2, 'personal', 'm', 0, 0, 5, 5, false, 'CNY', '{"modelId":"m"}'::jsonb) RETURNING id`, at, user).Scan(&usageID)
	})
	defer e.exec(t, `UPDATE platform.usage_record SET settled = true WHERE id = $1`, usageID)

	_, err := e.svc.OpenBillingPeriod(context.Background(), m)
	if !errors.Is(err, ErrBillingPeriodNotReady) {
		t.Fatalf("上一账期有未结算用量时应返回 ErrBillingPeriodNotReady，实际 %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_account WHERE period = $1::date`, m.Format("2006-01-02")); n != 0 {
		t.Fatalf("未结算时不应创建新账期账户/结转，实际 %d 行", n)
	}
	// 结算后重试：正常开启并结转（100+0-20=80，cap 50 → 50）。
	e.exec(t, `UPDATE platform.usage_record SET settled = true WHERE id = $1`, usageID)
	res, err := e.svc.OpenBillingPeriod(context.Background(), m)
	if err != nil {
		t.Fatalf("结算后应可开启账期: %v", err)
	}
	if res.OrgAccounts != 1 || res.CarryOverMicros != 50_000_000 {
		t.Fatalf("开启结果异常: %+v", res)
	}
	orgNew := e.billingAccountID(t, "org", orgID, m.Format("2006-01-02"))
	if got := e.billingAccountValues(t, orgNew); got != "100.000000|0.000000|50.000000" { // ADR-196：组织预算延续上期
		t.Fatalf("组织新账期 = %s", got)
	}
}

// 审计 H1：组织目标账期账户尚不存在时，org_admin 不能设置部门预算（避免月初绕过组织可用额度上限）。
func TestBillingOrgAdminBudgetRejectedWhenOrgAccountMissing(t *testing.T) {
	m := billingUniqueMonth()
	mStr := m.Format("2006-01-02")
	now := m.AddDate(0, 0, 5)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingDeploymentID(t)
	dept := e.seedBillingDept(t, uniq("h1_dept"))
	oa := e.seedUser(t, uniq("h1_oa"))
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, oa, dept)
		return err
	})
	pOA := principal(oa)
	// 组织账户缺失：拒绝（此前会跳过上限检查）。
	_, err := e.invoke(t, pOA, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": mStr, "budget": 9999})
	wantCode(t, err, contract.CodeForbidden)

	// 组织账户开启（可用额度 10）：超过 10 拒绝，≤10 允许。
	e.billingSeedAccount(t, "org", orgID, mStr, "10", "0", "0")
	_, err = e.invoke(t, pOA, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": mStr, "budget": 11})
	wantCode(t, err, contract.CodeForbidden)
	if got := e.mustInvoke(t, pOA, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": mStr, "budget": 5}); got["budget"].(float64) != 5 {
		t.Fatalf("组织账户存在且 ≤ 可用额度时应允许: %v", got)
	}
}

// 审计 H4：单行坏数据（reserved 为负）不阻塞同批后续过期预扣回收；错误汇总返回。
func TestBillingReclaimBadRowDoesNotBlockOthers(t *testing.T) {
	now := time.Date(2031, 5, 1, 12, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.billingEnsureAuditPartitions(t, now)
	user := e.seedUser(t, uniq("h4_u"))
	old := now.Add(-2 * time.Hour)
	insert := func(reserved string) int64 {
		var id int64
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, purpose, model_id, input_tokens, output_tokens, cost, reserved, settled, currency, price_snapshot)
VALUES ($1, $2, 'personal', 'm', 0, 0, 0, $3::numeric, false, 'CNY', '{"modelId":"m"}'::jsonb) RETURNING id`, old, user, reserved).Scan(&id)
		})
		return id
	}
	badID := insert("-1")
	goodID := insert("5")
	// usage_record 不授予 platform_rw DELETE 权限；测试用超级用户清理，避免坏行污染共享部署的其它回收测试。
	conn, cerr := pgx.Connect(context.Background(), e.env.SuperuserDSN)
	if cerr != nil {
		t.Fatalf("连接超级用户清理: %v", cerr)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM platform.usage_record WHERE id = ANY($1)`, []int64{badID, goodID})
		_ = conn.Close(context.Background())
	}()

	res, err := e.svc.ReclaimExpiredReservations(context.Background(), 0)
	if err != nil {
		t.Fatalf("坏行应被隔离而不是返回错误: %v", err)
	}
	if res.Reclaimed < 1 || res.Quarantined != 1 || len(res.QuarantinedIDs) != 1 || res.QuarantinedIDs[0] != badID {
		t.Fatalf("应回收好行并隔离坏行: %+v", res)
	}
	var goodSettled, badSettled, badQuarantined bool
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT settled FROM platform.usage_record WHERE id = $1`, goodID).Scan(&goodSettled); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT settled, COALESCE((price_snapshot->>'quarantined')::boolean, false) FROM platform.usage_record WHERE id = $1`, badID).Scan(&badSettled, &badQuarantined); err != nil {
			return err
		}
		return nil
	})
	if !goodSettled {
		t.Fatalf("好行应被回收标记 settled=true")
	}
	if !badSettled || !badQuarantined {
		t.Fatalf("坏行应隔离（settled=true + quarantined=true），实际 settled=%v quarantined=%v", badSettled, badQuarantined)
	}
	// 隔离写 error 审计（不静默）。
	var n int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit WHERE capability_id = $1 AND outcome = 'error' AND result_summary->>'usageRecordId' = $2`,
			billingAuditReclaim, strconv.FormatInt(badID, 10)).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("隔离审计行 = %d，want 1", n)
	}
}

// 审计 B3：坏行位于上一账期/更早账期时，MaintainBilling 仍应隔离坏行并完成开账期（不能永久停摆）。
func TestBillingQuarantinedBadRowDoesNotBlockMaintain(t *testing.T) {
	m := billingUniqueMonth()
	prev := m.AddDate(0, -1, 0)
	now := m.Add(10 * time.Minute)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingCarryOverLimit)
	e.billingSetCarryOverLimit(t, "50")
	e.billingEnsureAuditPartitions(t, now)
	e.billingEnsureAuditPartitions(t, prev.AddDate(0, 0, 15))
	orgID := e.billingDeploymentID(t)
	user := e.seedUser(t, uniq("b3_u"))
	// 上一账期坏行（reserved=-1）与正常账户；上一账期 used=20（含坏行预留 0 假设）。
	e.billingSeedAccount(t, "org", orgID, prev.Format("2006-01-02"), "100", "20", "0")
	var badID int64
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, purpose, model_id, input_tokens, output_tokens, cost, reserved, settled, currency, price_snapshot)
VALUES ($1, $2, 'personal', 'm', 0, 0, 0, -1, false, 'CNY', '{"modelId":"m"}'::jsonb) RETURNING id`, prev.AddDate(0, 0, 5), user).Scan(&badID)
	})
	conn, cerr := pgx.Connect(context.Background(), e.env.SuperuserDSN)
	if cerr != nil {
		t.Fatalf("连接超级用户: %v", cerr)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM platform.usage_record WHERE id = $1`, badID)
		_ = conn.Close(context.Background())
	}()

	res, err := e.svc.MaintainBilling(context.Background())
	if err != nil {
		t.Fatalf("坏行不应阻塞维护/开账期: %v", err)
	}
	if res.Reclaim.Quarantined != 1 || res.Period.OrgAccounts != 1 {
		t.Fatalf("应隔离坏行并开启账期: %+v", res)
	}
	orgNew := e.billingAccountID(t, "org", orgID, m.Format("2006-01-02"))
	if got := e.billingAccountValues(t, orgNew); got != "100.000000|0.000000|50.000000" { // ADR-196：组织预算延续上期
		t.Fatalf("组织新账期 = %s（100-20=80，cap 50 → 50）", got)
	}
	// 再次维护幂等：坏行已隔离，不再报错、不重复开账期。
	res2, err := e.svc.MaintainBilling(context.Background())
	if err != nil {
		t.Fatalf("坏行隔离后二次维护应成功: %v", err)
	}
	if res2.Reclaim.Quarantined != 0 || res2.Period.OrgAccounts != 0 {
		t.Fatalf("二次维护应幂等: %+v", res2)
	}
}

// 审计 M5：无 org 待办时，部门/用户异常非 0 carry_over 也应归零（快速路径不能跳过）。
func TestBillingOpenPeriodResetsDeptCarryEvenOnFastPath(t *testing.T) {
	m := billingUniqueMonth()
	mStr := m.Format("2006-01-02")
	now := m.AddDate(0, 0, 5)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	dept := e.seedBillingDept(t, uniq("m5_dept"))
	// 目标账期已有部门行且 carry_over 异常非 0；无上期账户/无 org 待办。
	e.billingSeedAccount(t, "department", dept, mStr, "20", "0", "7")
	res, err := e.svc.OpenBillingPeriod(context.Background(), m)
	if err != nil {
		t.Fatalf("OpenBillingPeriod: %v", err)
	}
	_ = res
	id := e.billingAccountID(t, "department", dept, mStr)
	if got := e.billingAccountValues(t, id); got != "20.000000|0.000000|0.000000" {
		t.Fatalf("部门 carry_over 应归零: %s", got)
	}
}
