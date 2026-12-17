package platform

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 20.5 节 / ADR-196：计费总开关（默认只计量不拦截）、账户按需开通、账期按平台时区懒创建、并发预扣不超额。

// billingSetSetting 写一个平台设置（测试结束恢复原值；共享测试库）。
func (e *testEnv) billingSetSetting(t *testing.T, key, jsonValue string) {
	t.Helper()
	e.isolateSettings(t, key)
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, jsonValue)
}

// billingUseDeployment 设置独占的 deployment_id（组织账户按部署派生），返回组织账户 owner_id。
func (e *testEnv) billingUseDeployment(t *testing.T) uuid.UUID {
	t.Helper()
	dep := uniq("bill-dep")
	e.billingSetSetting(t, store.SettingDeploymentID, fmt.Sprintf("%q", dep))
	return billingOrgIDForDeployment(dep)
}

func (e *testEnv) billingAccountCount(t *testing.T, ownerID uuid.UUID) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM platform.billing_account WHERE owner_id = $1`, ownerID)
}

func TestBillingMeteringOnlyByDefault(t *testing.T) {
	m := billingUniqueMonth()
	now := m.AddDate(0, 0, 3)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingEnforce, SettingBillingUserDailyLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget)
	e.billingEnsureAuditPartitions(t, now)
	e.billingUseDeployment(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("meter_u"))

	t.Run("无价目无账户仍放行并计量", func(t *testing.T) {
		res, err := e.svc.BillingReserveCall(ctx, BillingCallInput{UserID: user, Purpose: "personal", ModelID: uniq("nopx"), PromptTokens: 100, MaxTokens: 100})
		if err != nil {
			t.Fatalf("只计量模式不应拒绝: %v", err)
		}
		if err := e.svc.BillingSettleCall(ctx, res, 10, 5); err != nil {
			t.Fatalf("结算: %v", err)
		}
		got := e.billingScalar(t, `SELECT settled::text || '|' || cost::text || '|' || coalesce(price_snapshot->>'priceMissing','') || '|' || coalesce(price_snapshot->>'enforced','')
FROM platform.usage_record WHERE id = $1`, res.UsageRecordID)
		if got != "true|0.000000|true|false" {
			t.Fatalf("usage_record = %s", got)
		}
		if n := e.billingAccountCount(t, user); n != 0 {
			t.Fatalf("没有可继承预算时不应自动建用户账户: %d", n)
		}
	})
	t.Run("有价目无账户按价计费", func(t *testing.T) {
		model := uniq("meter_px")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
		res, err := e.svc.BillingReserveCall(ctx, BillingCallInput{UserID: user, Purpose: "personal", ModelID: model, PromptTokens: 100, MaxTokens: 100})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.BillingSettleCall(ctx, res, 10, 5); err != nil {
			t.Fatal(err)
		}
		if got := e.billingScalar(t, `SELECT cost::text FROM platform.usage_record WHERE id = $1`, res.UsageRecordID); got != "0.000020" {
			t.Fatalf("cost = %s", got)
		}
	})
	t.Run("超出预算只记录不拦截且不写透支流水", func(t *testing.T) {
		model := uniq("meter_over")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
		u2 := e.seedUser(t, uniq("meter_over_u"))
		acct := e.billingSeedAccount(t, "user", u2, billingPeriodStart(now).Format("2006-01-02"), "0.000001", "0", "0")
		res, err := e.svc.BillingReserveCall(ctx, BillingCallInput{UserID: u2, Purpose: "personal", ModelID: model, PromptTokens: 1000, MaxTokens: 1000})
		if err != nil {
			t.Fatalf("只计量模式超预算不应拒绝: %v", err)
		}
		if err := e.svc.BillingSettleCall(ctx, res, 1000, 1000); err != nil {
			t.Fatal(err)
		}
		if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE id = $1`, acct); got != "0.003000" {
			t.Fatalf("账户 used 应按实际计量: %s", got)
		}
		if n := e.billingLedgerCount(t, acct, "overdraft"); n != 0 {
			t.Fatalf("只计量模式不写透支流水: %d", n)
		}
	})
}

func TestBillingEnforceLazyPeriodAccounts(t *testing.T) {
	m := billingUniqueMonth()
	next := m.AddDate(0, 1, 0)
	now := next.Add(3 * time.Hour)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingEnforce, SettingBillingUserDailyLimit, SettingBillingCarryOverLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget)
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingUseDeployment(t)
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	model := uniq("lazy_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
	dept := e.seedBillingDept(t, uniq("lazy_d"))
	user := e.seedUser(t, uniq("lazy_u"))
	e.billingAddUserDept(t, user, dept)
	mStr, nStr := m.Format("2006-01-02"), next.Format("2006-01-02")

	t.Run("开启拦截但未设组织预算时拒绝", func(t *testing.T) {
		_, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: model, EstimateMicros: 100})
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeBudgetExceeded || ce.Details["missingAccount"] != true {
			t.Fatalf("缺组织预算应拒绝 missingAccount: %v", err)
		}
	})

	// 上期（已结束、仍有未结算预扣不影响）账户：组织 100、部门 2、用户 1。
	e.billingSeedAccount(t, "org", orgID, mStr, "100", "30", "0")
	e.billingSeedAccount(t, "department", dept, mStr, "2", "0", "0")
	e.billingSeedAccount(t, "user", user, mStr, "1", "0", "0")
	t.Run("新账期在预扣时懒创建并延续上期预算", func(t *testing.T) {
		r, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: model, EstimateMicros: 100})
		if err != nil {
			t.Fatalf("懒创建当期后应放行: %v", err)
		}
		for _, c := range []struct {
			typ   string
			owner uuid.UUID
			want  string
		}{{"org", orgID, "100.000000|0.000100|0.000000"}, {"department", dept, "2.000000|0.000100|0.000000"}, {"user", user, "1.000000|0.000100|0.000000"}} {
			if got := e.billingAccountValues(t, e.billingAccountID(t, c.typ, c.owner, nStr)); got != c.want {
				t.Fatalf("%s 当期账户 = %s，want %s", c.typ, got, c.want)
			}
		}
		if err := e.billingSettleCall(t, r, BillingUsage{InputTokens: 10}); err != nil {
			t.Fatalf("结算: %v", err)
		}
		if got := e.billingAccountValues(t, e.billingAccountID(t, "user", user, nStr)); got != "1.000000|0.000010|0.000000" {
			t.Fatalf("结算后用户账户 = %s", got)
		}
	})
	t.Run("无上期账户的新员工按默认预算开通，未设默认则该层不限额", func(t *testing.T) {
		u2 := e.seedUser(t, uniq("lazy_new"))
		if _, err := e.billingReserveCall(t, BillingReserveInput{UserID: u2, Purpose: "personal", ModelID: model, EstimateMicros: 100}); err != nil {
			t.Fatalf("未设默认预算时用户层不限额: %v", err)
		}
		if n := e.billingAccountCount(t, u2); n != 0 {
			t.Fatalf("未设默认预算不建账户: %d", n)
		}
		e.billingSetSetting(t, SettingBillingDefaultUserBudget, "0.0002")
		u3 := e.seedUser(t, uniq("lazy_def"))
		if _, err := e.billingReserveCall(t, BillingReserveInput{UserID: u3, Purpose: "personal", ModelID: model, EstimateMicros: 150}); err != nil {
			t.Fatalf("默认预算内应放行: %v", err)
		}
		if got := e.billingAccountValues(t, e.billingAccountID(t, "user", u3, nStr)); got != "0.000200|0.000150|0.000000" {
			t.Fatalf("默认预算账户 = %s", got)
		}
		if _, err := e.billingReserveCall(t, BillingReserveInput{UserID: u3, Purpose: "personal", ModelID: model, EstimateMicros: 100}); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeBudgetExceeded {
			t.Fatalf("超出默认预算应拒绝: %v", err)
		}
	})
}

func TestBillingPeriodUsesPlatformTimezone(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("缺少时区数据")
	}
	// UTC 11 月 30 日 17:00 = 北京时间 12 月 1 日 01:00：账期与自然日都应按平台时区落在 12 月。
	base := billingUniqueMonth().AddDate(0, 1, 0) // 某个 1 日
	now := base.Add(-7 * time.Hour)
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Location = loc
	})
	e.isolateSettings(t, SettingBillingEnforce, SettingBillingUserDailyLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget)
	e.billingEnsureAuditPartitions(t, now)
	e.billingUseDeployment(t)
	e.billingSetSetting(t, SettingBillingDefaultUserBudget, "1")
	model := uniq("tz_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
	user := e.seedUser(t, uniq("tz_u"))
	if _, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: model, EstimateMicros: 100}); err != nil {
		t.Fatal(err)
	}
	if got := e.billingScalar(t, `SELECT period::text FROM platform.billing_account WHERE owner_id = $1`, user); got != base.Format("2006-01-02") {
		t.Fatalf("账期应按平台时区为 %s，得到 %s", base.Format("2006-01-02"), got)
	}
	if got := e.billingScalar(t, `SELECT day::text FROM platform.billing_daily WHERE user_id = $1`, user); got != base.Format("2006-01-02") {
		t.Fatalf("日限额自然日应按平台时区为 %s，得到 %s", base.Format("2006-01-02"), got)
	}
}

// A1 验收：并发预扣不超额（条件 UPDATE；多事务同时预扣，成功数 × 估算 ≤ 预算）。
func TestBillingConcurrentReserveNoOverspend(t *testing.T) {
	m := billingUniqueMonth()
	now := m.AddDate(0, 0, 5)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingEnforce, SettingBillingUserDailyLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget)
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingUseDeployment(t)
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	mStr := m.Format("2006-01-02")
	e.billingSeedAccount(t, "org", orgID, mStr, "1000", "0", "0")
	user := e.seedUser(t, uniq("conc_u"))
	userAcct := e.billingSeedAccount(t, "user", user, mStr, "0.001", "0", "0") // 1000 微元 = 10 次 × 100
	model := uniq("conc_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})

	var ok, rejected, other atomic.Int64
	g, _ := run.WithContext(context.Background())
	for i := 0; i < 40; i++ {
		g.Go(fmt.Sprintf("reserve-%d", i), func(ctx context.Context) error {
			err := store.InTx(ctx, e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
				_, err := e.svc.BillingReserve(ctx, tx, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: model, EstimateMicros: 100})
				return err
			})
			switch ce := contract.AsError(err); {
			case err == nil:
				ok.Add(1)
			case ce != nil && ce.Code == contract.CodeBudgetExceeded:
				rejected.Add(1)
			default:
				other.Add(1)
				t.Errorf("意外错误: %v", err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if ok.Load() != 10 || rejected.Load() != 30 || other.Load() != 0 {
		t.Fatalf("成功 %d / 拒绝 %d / 其它 %d，want 10/30/0", ok.Load(), rejected.Load(), other.Load())
	}
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE id = $1`, userAcct); got != "0.001000" {
		t.Fatalf("用户账户 used = %s，want 0.001000（不超额）", got)
	}
}

// ADR-197：提供方不返回 usage 时按字节估算并标记 estimated。
func TestBillingSettleEstimatedFlag(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingBillingEnforce)
	e.billingUseDeployment(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("est_u"))
	model := uniq("est_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
	res, err := e.svc.BillingReserveCall(ctx, BillingCallInput{UserID: user, Purpose: "build", ModelID: model, PromptTokens: 10, MaxTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.BillingSettleUsage(ctx, res, BillingUsage{InputTokens: 7, OutputTokens: 3, Estimated: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.billingScalar(t, `SELECT estimated::text || '|' || input_tokens || '|' || output_tokens FROM platform.usage_record WHERE id = $1`, res.UsageRecordID); got != "true|7|3" {
		t.Fatalf("usage_record = %s", got)
	}
}

func TestEstimateMissingUsage(t *testing.T) {
	cases := []struct {
		name            string
		in, out         int64
		promptBytes     int
		outputBytes     int
		wantIn, wantOut int64
		wantEstimated   bool
	}{
		{"提供方返回 usage 原样使用", 12, 3, 400, 40, 12, 3, false},
		{"usage 全 0 且有输出按字节估算", 0, 0, 400, 41, 100, 11, true},
		{"usage 全 0 且无输出仍按输入估算", 0, 0, 400, 0, 100, 0, true},
		{"无任何字节不估算", 0, 0, 0, 0, 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := EstimateMissingUsage(BillingUsage{InputTokens: c.in, OutputTokens: c.out}, c.promptBytes, c.outputBytes)
			if got.InputTokens != c.wantIn || got.OutputTokens != c.wantOut || got.Estimated != c.wantEstimated {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
