package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 永久日账本与部门快照（第 21.16.8 节，ADR-282）。

func TestUsageDeptSnapshotAndDailyLedger(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	e.isolateSettings(t, SettingUsageDailyThrough, SettingUsageRetentionDays)
	loc, _ := time.LoadLocation(e.svc.summaryLoc())
	now := time.Now().In(loc)
	// 固定时钟：today、预扣写入与 RollupUsageDaily 必须使用同一时刻，午夜整点运行时不会把明细归到另一天。
	e.svc.d.Now = func() time.Time { return now }
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	model := uniq("ledger_m")
	deptA := e.seedBillingDept(t, uniq("ledger_a"))
	deptB := e.seedBillingDept(t, uniq("ledger_b"))
	u := e.seedUser(t, uniq("ledger_u"))
	e.billingAddUserDept(t, u, deptA)
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})

	// 部门快照：预扣写行时取当时的主部门；调岗后新记录归新部门，旧记录不变。
	reserve := func() int64 {
		res, err := e.svc.BillingReserveCall(context.Background(), BillingCallInput{UserID: u, Purpose: "personal", ModelID: model,
			PromptTokens: 10, MaxTokens: 10, RequestID: uniq("ledger-req")})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.BillingSettleUsage(context.Background(), res, BillingUsage{InputTokens: 100, OutputTokens: 10, CacheWriteTokens: 5}); err != nil {
			t.Fatal(err)
		}
		return res.UsageRecordID
	}
	first := reserve()
	e.exec(t, `UPDATE platform.user_department SET is_primary = false WHERE user_id = $1`, u)
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, u, deptB)
	second := reserve()
	var d1, d2 uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT department_id FROM platform.usage_record WHERE id = $1`, first).Scan(&d1); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT department_id FROM platform.usage_record WHERE id = $1`, second).Scan(&d2)
	})
	if d1 != deptA || d2 != deptB {
		t.Fatalf("部门应为写入时快照: first=%s second=%s", d1, d2)
	}

	// 历史明细：3 天前与 400 天前各一条（已结清）
	old3 := today.AddDate(0, 0, -3).Add(2 * time.Hour)
	old400 := today.AddDate(0, 0, -400).Add(2 * time.Hour)
	for _, at := range []time.Time{old3, old400} {
		e.exec(t, `INSERT INTO platform.usage_record (at, user_id, department_id, purpose, model_id, input_tokens, output_tokens,
 cache_read_tokens, cache_write_tokens, cost, reserved, settled, currency, price_snapshot, estimated)
VALUES ($1, $2, $3, 'routine', $4, 1000, 100, 50, 0, 0.5, 0, true, 'CNY', '{}'::jsonb, true)`, at, u, deptA, model)
	}

	// 首次汇总回填全部历史；再次汇总幂等
	for range 2 {
		if _, err := e.svc.RollupUsageDaily(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var calls, est, cw int64
	var cost string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(sum(calls),0), coalesce(sum(estimated_calls),0), coalesce(sum(cache_write_tokens),0), coalesce(sum(cost),0)::text
FROM platform.usage_daily WHERE user_id = $1`, u).Scan(&calls, &est, &cw, &cost)
	})
	if calls != 4 || est != 2 || cw != 10 {
		t.Fatalf("日账本: calls=%d estimated=%d cacheWrite=%d cost=%s", calls, est, cw, cost)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_daily WHERE user_id = $1 AND department_id = $2 AND day = $3::date`, u, deptA, old3.Format("2006-01-02")); n != 1 {
		t.Fatal("日账本按日、按写入时部门汇总")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_daily WHERE user_id = $1 AND department_id = $2`, u, deptB); n != 1 {
		t.Fatal("调岗后的用量归新部门")
	}

	// 报表：整日范围走日账本 + 今日明细，与全读明细的合计一致
	day := func(t time.Time) string { return t.Format(time.RFC3339) } // 平台时区零点
	from := day(today.AddDate(0, 0, -10))
	to := day(today.AddDate(0, 0, 1))
	ledger := e.mustInvoke(t, e.admin, "platform.billing.usage.summary", map[string]any{"from": from, "to": to, "groupBy": "department", "userId": u})
	detail := e.mustInvoke(t, e.admin, "platform.billing.usage.summary", map[string]any{"from": from, "to": to, "groupBy": "department", "userId": u, "timeZone": "UTC"})
	if ledger["source"] != "mixed" || detail["source"] != "detail" {
		t.Fatalf("source: ledger=%v detail=%v", ledger["source"], detail["source"])
	}
	lt, dt := ledger["totals"].(map[string]any), detail["totals"].(map[string]any)
	if lt["calls"] != float64(3) || lt["calls"] != dt["calls"] || lt["cacheWriteTokens"] != float64(10) {
		t.Fatalf("合计不一致: ledger=%v detail=%v", lt, dt)
	}
	if len(ledger["items"].([]any)) != 2 {
		t.Fatalf("按部门（快照）分两组: %v", ledger["items"])
	}

	// 保留期：删除早于 "水位 − 保留天数" 的明细，日账本仍可查
	e.billingSetSetting(t, SettingUsageRetentionDays, "300")
	r, err := e.svc.RollupUsageDaily(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.DeletedDetails < 1 {
		t.Fatalf("应删除过期明细: %+v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE user_id = $1`, u); n != 3 {
		t.Fatalf("剩余明细 = %d，want 3", n)
	}
	d400 := today.AddDate(0, 0, -400)
	sum := e.mustInvoke(t, e.admin, "platform.billing.usage.summary", map[string]any{"from": day(d400),
		"to": day(d400.AddDate(0, 0, 1)), "groupBy": "day", "userId": u})
	if sum["source"] != "ledger" || len(sum["items"].([]any)) != 1 {
		t.Fatalf("过期明细删除后日账本仍可查: %v", sum)
	}
	// 无效设置
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingUsageRetentionDays, "value": -1}); err == nil {
		t.Fatal("保留天数为负应校验失败")
	}
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingUsageDailyThrough, "value": "2020-01-01"}); err == nil {
		t.Fatal("日账本水位应只读")
	}
}
