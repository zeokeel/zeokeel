package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func (e *testEnv) billingDeploymentID(t *testing.T) uuid.UUID {
	t.Helper()
	var id string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT value #>> '{}' FROM platform.setting WHERE key = 'deployment_id'`).Scan(&id)
	})
	return billingOrgIDForDeployment(id)
}

func (e *testEnv) seedBillingDept(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, name, status) VALUES ($1, $2, 'active')`, id, name); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0)`, id)
		return err
	})
	return id
}

func (e *testEnv) billingAddUserDept(t *testing.T, user, dept uuid.UUID) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, user, dept)
		return err
	})
}

func (e *testEnv) billingScalar(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var got string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&got)
	})
	return got
}

func TestBillingPriceSetListAndOverlap(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	model := uniq("billing_model")

	first := e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{
		"modelId": model, "inputPerMtok": 2.5, "outputPerMtok": 10, "cacheReadPerMtok": 0.5, "currency": "CNY",
	})
	if first["modelId"] != model || first["inputPerMtok"].(float64) != 2.5 || first["outputPerMtok"].(float64) != 10 {
		t.Fatalf("price.set 输出: %v", first)
	}
	if first["effectiveTo"] != nil {
		t.Fatalf("新价目 effectiveTo 应为空: %v", first)
	}

	now = now.Add(5 * time.Minute)
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{
		"modelId": model, "inputPerMtok": 3, "outputPerMtok": 12, "currency": "CNY",
	})
	out := e.mustInvoke(t, e.admin, "platform.billing.price.list", map[string]any{"modelId": model})
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("应有两个价目区间，得到: %v", out)
	}
	newest := items[0].(map[string]any)
	old := items[1].(map[string]any)
	if old["effectiveTo"] == nil || newest["effectiveTo"] != nil {
		t.Fatalf("旧区间应被关闭、新区间应生效: old=%v new=%v", old, newest)
	}

	// 新价目的生效时间早于当前仍生效的区间起点 → 冲突，不得制造重叠
	_, err := e.invoke(t, e.admin, "platform.billing.price.set", map[string]any{
		"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2, "effectiveFrom": "2026-12-14T10:02:00Z",
	})
	wantCode(t, err, contract.CodeConflict)
}

func TestBillingAccountsBudgetTopupAdjustAndScope(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	user := e.seedUser(t, uniq("bill_u"))
	other := e.seedUser(t, uniq("bill_o"))
	dept := e.seedBillingDept(t, uniq("bill_d"))
	org := e.billingDeploymentID(t)

	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": org.String(), "period": "2026-12", "budget": 1000})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 100})
	userOut := e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": user.String(), "period": "2026-12", "budget": 50})
	if userOut["budget"].(float64) != 50 {
		t.Fatalf("账户预算: %v", userOut)
	}
	accountID := userOut["id"].(string)

	top := e.mustInvoke(t, e.admin, "platform.billing.account.topup", map[string]any{"accountId": accountID, "amount": 20, "note": "充值"})
	if top["budget"].(float64) != 70 {
		t.Fatalf("充值后预算 = %v，want 70", top["budget"])
	}
	adj := e.mustInvoke(t, e.admin, "platform.billing.account.adjust", map[string]any{"accountId": accountID, "amount": -5, "note": "调整"})
	if adj["budget"].(float64) != 65 {
		t.Fatalf("调整后预算 = %v，want 65", adj["budget"])
	}
	if _, err := e.invoke(t, e.admin, "platform.billing.account.adjust", map[string]any{"accountId": accountID, "amount": -1000}); err == nil {
		t.Fatal("调整后预算为负应报错")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = $1 AND kind IN ('topup','adjust')`, accountID); n != 2 {
		t.Fatalf("流水应有 2 条充值与调整，得到 %d", n)
	}

	// 普通用户只能看自己的账户；看别人的应 forbidden
	uout := e.mustInvoke(t, principal(user), "platform.billing.account.list", map[string]any{})
	uitems, _ := uout["items"].([]any)
	if len(uitems) != 1 {
		t.Fatalf("普通用户应只看得到自己的账户，得到: %v", uout)
	}
	otherOut := e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": other.String(), "period": "2026-12", "budget": 10})
	_, err := e.invoke(t, principal(user), "platform.billing.account.get", map[string]any{"accountId": otherOut["id"]})
	wantCode(t, err, contract.CodeForbidden)
}

func TestBillingReservePriceMissing(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	user := e.seedUser(t, uniq("bill_pm"))
	e.billingSetSetting(t, SettingBillingEnforce, "true") // 本用例验证拦截（ADR-196：默认只计量）
	dept := e.seedBillingDept(t, uniq("bill_pmd"))
	e.billingAddUserDept(t, user, dept)
	org := e.billingDeploymentID(t)
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": org.String(), "period": "2026-12", "budget": 1000})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 100})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": user.String(), "period": "2026-12", "budget": 100})
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: "no-such-model", EstimateMicros: 1000})
		return err
	})
	wantCode(t, err, contract.CodePriceMissing)
}

func TestBillingAccountSetBudgetOrgAdminScope(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	dept := e.seedBillingDept(t, uniq("bill_od"))
	otherDept := e.seedBillingDept(t, uniq("bill_ood"))
	orgAdmin := e.seedUser(t, uniq("bill_oa"))
	org := e.billingDeploymentID(t)
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": org.String(), "period": "2026-12", "budget": 1000})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 100})
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept)
		return err
	})
	p := principal(orgAdmin)
	// 调低本部门预算：允许
	lowered := e.mustInvoke(t, p, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 80})
	if lowered["budget"].(float64) != 80 {
		t.Fatalf("调低后预算 = %v", lowered["budget"])
	}
	// 调高本部门预算：拒绝
	_, err := e.invoke(t, p, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 120})
	wantCode(t, err, contract.CodeForbidden)
	// 超出管理范围的部门：拒绝
	_, err = e.invoke(t, p, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": otherDept.String(), "period": "2026-12", "budget": 10})
	wantCode(t, err, contract.CodeForbidden)
	// 不能设置用户/组织账户
	user := e.seedUser(t, uniq("bill_ou"))
	_, err = e.invoke(t, p, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": user.String(), "period": "2026-12", "budget": 10})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, p, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "period": "2026-12", "budget": 10})
	wantCode(t, err, contract.CodeForbidden)
}

func TestBillingUsageQueryScope(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	dept1 := e.seedBillingDept(t, uniq("bill_q1"))
	dept2 := e.seedBillingDept(t, uniq("bill_q2"))
	user1 := e.seedUser(t, uniq("bill_qu1"))
	user1b := e.seedUser(t, uniq("bill_qu1b"))
	user2 := e.seedUser(t, uniq("bill_qu2"))
	orgAdmin := e.seedUser(t, uniq("bill_qoa"))
	e.billingAddUserDept(t, user1, dept1)
	e.billingAddUserDept(t, user1b, dept1)
	e.billingAddUserDept(t, user2, dept2)
	model := uniq("billing_qm")
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept1); err != nil {
			return err
		}
		for _, u := range []uuid.UUID{user1, user1b, user2} {
			dept := dept1
			if u == user2 {
				dept = dept2
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.usage_record
(at, user_id, department_id, purpose, model_id, input_tokens, output_tokens, cost, reserved, settled, currency, price_snapshot)
VALUES ($1, $2, $3, 'personal', $4, 10, 5, 0.0001, 0.0001, true, 'CNY', '{}'::jsonb)`, now, u, dept, model); err != nil {
				return err
			}
		}
		return nil
	})
	args := map[string]any{"from": "2026-12-01T00:00:00Z", "to": "2026-12-15T00:00:00Z", "modelId": model}
	// 普通用户：只看本人；指定他人 → forbidden；查询不在的部门 → forbidden
	outU := e.mustInvoke(t, principal(user1), "platform.billing.usage.query", args)
	if items := outU["items"].([]any); len(items) != 1 {
		t.Fatalf("普通用户应只看到 1 条本人用量，得到 %v", outU)
	}
	_, err := e.invoke(t, principal(user1), "platform.billing.usage.query", map[string]any{
		"from": args["from"], "to": args["to"], "modelId": model, "userId": user2.String(),
	})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, principal(user1), "platform.billing.usage.query", map[string]any{
		"from": args["from"], "to": args["to"], "modelId": model, "departmentId": dept2.String(),
	})
	wantCode(t, err, contract.CodeForbidden)
	// 分级管理员：看所辖部门（user1 与 user1b）；按 userId 过滤只返回该用户
	outOA := e.mustInvoke(t, principal(orgAdmin), "platform.billing.usage.query", args)
	if items := outOA["items"].([]any); len(items) != 2 {
		t.Fatalf("分级管理员应看到所辖部门 2 条，得到 %v", outOA)
	}
	outOAFiltered := e.mustInvoke(t, principal(orgAdmin), "platform.billing.usage.query", map[string]any{
		"from": args["from"], "to": args["to"], "modelId": model, "userId": user1b.String(),
	})
	if items := outOAFiltered["items"].([]any); len(items) != 1 {
		t.Fatalf("按 userId 过滤应只返回该用户 1 条，得到 %v", outOAFiltered)
	}
	_, err = e.invoke(t, principal(orgAdmin), "platform.billing.usage.query", map[string]any{
		"from": args["from"], "to": args["to"], "modelId": model, "departmentId": dept2.String(),
	})
	wantCode(t, err, contract.CodeForbidden)
	// 平台管理员：全部 3 条
	outAdmin := e.mustInvoke(t, e.admin, "platform.billing.usage.query", args)
	if items := outAdmin["items"].([]any); len(items) != 3 {
		t.Fatalf("平台管理员应看到 3 条，得到 %v", outAdmin)
	}
}

func TestBillingAlert80Notifications(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	user := e.seedUser(t, uniq("bill_a80_u"))
	orgAdmin := e.seedUser(t, uniq("bill_a80_oa"))
	platformAdmin := e.seedUser(t, uniq("bill_a80_pa"))
	dept := e.seedBillingDept(t, uniq("bill_a80_d"))
	e.billingAddUserDept(t, user, dept)
	org := e.billingDeploymentID(t)
	model := uniq("billing_a80_m")
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, platformAdmin)
		return err
	})
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	// 组织账户按固定账期共享（-count=2/重跑时复用）；先复位 used 与 80% 标记，避免上次运行已告警导致计数不稳。
	e.exec(t, `UPDATE platform.billing_account SET used = 0, alert_80_at = NULL WHERE owner_type = 'org' AND owner_id = $1 AND period = '2026-12-01'`, org)
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": org.String(), "period": "2026-12", "budget": 100})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 100})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": user.String(), "period": "2026-12", "budget": 100})

	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 85_000_000})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// 三个账户均达到 85%，各写一次通知：用户 1 条；所辖 org_admin 1 条（部门账户）；platform_admin 2 条（组织 + 部门）。
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1`, user); got != 1 {
		t.Fatalf("用户告警通知 = %d，want 1", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1`, orgAdmin); got != 1 {
		t.Fatalf("org_admin 告警通知 = %d，want 1", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1`, platformAdmin); got != 2 {
		t.Fatalf("platform_admin 告警通知 = %d，want 2", got)
	}
	// 告警可点开（ADR-245）：员工 → 我的用量；部门 → 计费预算页签；组织 → 计费概览
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND link = '{"page":"me_usage"}'::jsonb`, user); got != 1 {
		t.Fatalf("用户告警链接应到我的用量: %d", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND link = '{"page":"admin_billing","tab":"budgets"}'::jsonb`, orgAdmin); got != 1 {
		t.Fatalf("部门告警链接应到计费预算: %d", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND link->>'page' = 'admin_billing'`, platformAdmin); got != 2 {
		t.Fatalf("管理员告警链接应到计费: %d", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.billing_account WHERE owner_id = ANY($1::uuid[]) AND period = '2026-12-01' AND alert_80_at IS NULL`, []uuid.UUID{org, dept, user}); got != 0 {
		t.Fatalf("三个账户都应标记 alert_80_at，仍有 %d 个为空", got)
	}
	// 同账期再次预扣不重复告警
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 1_000_000})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1`, user); got != 1 {
		t.Fatalf("重复预扣后用户告警通知 = %d，want 1", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1`, platformAdmin); got != 2 {
		t.Fatalf("重复预扣后 platform_admin 告警通知 = %d，want 2", got)
	}
}

func TestBillingReserveSettleDailyLimitAndOverdraft(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingUserDailyLimit)
	user := e.seedUser(t, uniq("bill_r"))
	e.billingSetSetting(t, SettingBillingEnforce, "true") // 本用例验证拦截（ADR-196：默认只计量）
	dept := e.seedBillingDept(t, uniq("bill_rd"))
	e.billingAddUserDept(t, user, dept)
	org := e.billingDeploymentID(t)
	model := uniq("billing_rm")

	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": org.String(), "period": "2026-12", "budget": 1000})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 100})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": user.String(), "period": "2026-12", "budget": 10})

	var res *BillingReservation
	var reserveErr error
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		res, reserveErr = e.svc.BillingReserve(ctx, tx, BillingReserveInput{
			UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 1_500_000,
		})
		return reserveErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.UsageRecordID == 0 {
		t.Fatalf("预扣结果: %+v", res)
	}
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE owner_type='user' AND owner_id=$1 AND period='2026-12-01'`, user); got != "1.500000" {
		t.Fatalf("预扣后用户账户 used = %s", got)
	}
	if got := e.billingScalar(t, `SELECT reserved::text FROM platform.usage_record WHERE id=$1`, res.UsageRecordID); got != "1.500000" {
		t.Fatalf("usage_record.reserved = %s", got)
	}
	// 预扣之后改价：结算必须继续用 price_snapshot 中的旧价（2/8），不能按新价（4/16）。
	now = now.Add(time.Minute)
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 4, "outputPerMtok": 16})
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return e.svc.BillingSettle(ctx, tx, res, BillingUsage{InputTokens: 100_000, OutputTokens: 50_000})
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2/Mtok × 0.1M + 8/Mtok × 0.05M = 0.2 + 0.4 = 0.6
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE owner_type='user' AND owner_id=$1 AND period='2026-12-01'`, user); got != "0.600000" {
		t.Fatalf("结算后用户账户 used = %s", got)
	}
	if got := e.billingScalar(t, `SELECT cost::text || '|' || settled::text FROM platform.usage_record WHERE id=$1`, res.UsageRecordID); got != "0.600000|true" {
		t.Fatalf("结算后 usage_record = %s", got)
	}
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_daily WHERE user_id=$1 AND day='2026-12-14'`, user); got != "0.600000" {
		t.Fatalf("日用量 = %s", got)
	}
	// 重复结算返回 conflict
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return e.svc.BillingSettle(ctx, tx, res, BillingUsage{InputTokens: 1})
	})
	wantCode(t, err, contract.CodeConflict)

	// 日限额 1.0：已用 0.6，再预扣 0.5 应被拒绝，且事务回滚（账户 used 不变）
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('billing.user_daily_limit', '1'::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = now()`)
		return err
	})
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{
			UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 500_000,
		})
		return err
	})
	err = e.svc.WriteBillingReserveRejectionAudit(context.Background(), err) // 事务回滚后写拒绝审计（ADR-320）
	wantCode(t, err, contract.CodeBudgetExceeded)
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE owner_type='user' AND owner_id=$1 AND period='2026-12-01'`, user); got != "0.600000" {
		t.Fatalf("被拒绝后账户 used 应回滚，得到 %s", got)
	}

	// 月预算硬停：用户预算 0.05，预扣 0.1 应被拒绝
	tiny := e.seedUser(t, uniq("bill_tiny"))
	e.billingAddUserDept(t, tiny, dept)
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": tiny.String(), "period": "2026-12", "budget": 0.05})
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: tiny, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 100_000})
		return err
	})
	err = e.svc.WriteBillingReserveRejectionAudit(context.Background(), err) // 事务回滚后写拒绝审计（ADR-320）
	wantCode(t, err, contract.CodeBudgetExceeded)

	// 超额结算：用户预算 0.5，预扣 0.1 后实际 2.0，used 变为 2.0 并写 overdraft 流水 1.5
	def := e.seedUser(t, uniq("bill_over"))
	e.billingAddUserDept(t, def, dept)
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": def.String(), "period": "2026-12", "budget": 0.5})
	var r2 *BillingReservation
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r2, err = e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: def, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 100_000})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// 伪造/不匹配的预扣凭据被拒绝
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		bad := *r2
		bad.EstimateMicros = 999
		return e.svc.BillingSettle(ctx, tx, &bad, BillingUsage{InputTokens: 1})
	})
	wantCode(t, err, contract.CodeConflict)
	err = store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return e.svc.BillingSettle(ctx, tx, r2, BillingUsage{InputTokens: 1_000_000})
	})
	if err != nil {
		t.Fatal(err)
	}
	// 当前价目为 ¥4/Mtok 输入：1,000,000 input tokens → ¥4.0；用户预算 ¥0.5 → 透支 3.5
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE owner_type='user' AND owner_id=$1 AND period='2026-12-01'`, def); got != "4.000000" {
		t.Fatalf("超额结算后 used = %s", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_ledger l JOIN platform.billing_account a ON a.id = l.account_id
WHERE l.kind='overdraft' AND a.owner_type='user' AND a.owner_id=$1 AND l.amount=3.5`, def); n != 1 {
		t.Fatalf("应按 3.5 写一条 overdraft 流水，得到 %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id='platform.billing.overdraft' AND user_id=$1`, def); n != 1 {
		t.Fatalf("应写一条透支审计，得到 %d", n)
	}
}
