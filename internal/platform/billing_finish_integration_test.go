package platform

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 计费收尾测试共用的小工具（账户清理、直插账户、CSV 解析） ----

// billingSeedAccount 直接写入（或覆盖）某账期账户的 budget/used/carry_over，返回账户 ID。
func (e *testEnv) billingSeedAccount(t *testing.T, ownerType string, ownerID uuid.UUID, period, budget, used, carry string) uuid.UUID {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, $2, $3, $4::date, $5::numeric, $6::numeric, $7::numeric, now())
ON CONFLICT (owner_type, owner_id, period) DO UPDATE
SET budget = EXCLUDED.budget, used = EXCLUDED.used, carry_over = EXCLUDED.carry_over, updated_at = now()`,
			uuid.Must(uuid.NewV7()), ownerType, ownerID, period, budget, used, carry)
		return err
	})
	var id uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date`,
			ownerType, ownerID, period).Scan(&id)
	})
	return id
}

func (e *testEnv) billingAccountID(t *testing.T, ownerType string, ownerID uuid.UUID, period string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date`,
			ownerType, ownerID, period).Scan(&id)
	})
	return id
}

func (e *testEnv) billingLedgerCount(t *testing.T, accountID uuid.UUID, kind string) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = $1 AND kind = $2`, accountID, kind)
}

// billingParseCSV 解析对账 CSV 为二维表（保留表头行）。
func billingParseCSV(t *testing.T, raw string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatalf("解析 CSV 失败: %v\n%s", err, raw)
	}
	return rows
}

func billingSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

const billingExportHeader = "id,at,userId,departmentId,taskId,conversationId,app,purpose,modelId,inputTokens,outputTokens,cacheReadTokens,cost,reserved,currency,settled,reclaimed,requestId"

// TestBillingUsageExportCSV 覆盖对账 CSV 导出：范围/过滤、稳定排序、CSV 注入防护、行数/时间范围上限、权限、审计与幂等。
func TestBillingUsageExportCSV(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })

	user1 := e.seedUser(t, uniq("exp_u1"))
	user1b := e.seedUser(t, uniq("exp_u1b"))
	user2 := e.seedUser(t, uniq("exp_u2"))
	orgAdmin := e.seedUser(t, uniq("exp_oa"))
	dept1 := e.seedBillingDept(t, uniq("exp_d1"))
	dept2 := e.seedBillingDept(t, uniq("exp_d2"))
	e.billingAddUserDept(t, user1, dept1)
	e.billingAddUserDept(t, user1b, dept1)
	e.billingAddUserDept(t, user2, dept2)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept1)
		return err
	})

	// 使用独立的未来时间窗与唯一模型名（usage_record 不提供 DELETE 权限，记录只增不删；测试按时间与模型过滤隔离）。
	model := uniq("exp_model")
	evilModel := "=SUM(A1:A2)," + uniq("m")
	evilReq := "+cmd|' /C calc'!A0"
	capModel := uniq("exp_cap_model")

	insertUsage := func(at time.Time, user, dept uuid.UUID, purpose, m string, inTok, outTok, cacheTok int64, cost, reserved string, settled bool, req *string) int64 {
		var id int64
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			var reqArg any
			if req != nil {
				reqArg = *req
			}
			return tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, department_id, purpose, model_id, input_tokens, output_tokens, cache_read_tokens, cost, reserved, settled, currency, price_snapshot, request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10::numeric, $11, 'CNY', '{"modelId":"x"}'::jsonb, $12) RETURNING id`,
				at, user, dept, purpose, m, inTok, outTok, cacheTok, cost, reserved, settled, reqArg).Scan(&id)
		})
		return id
	}

	at1 := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
	at2 := time.Date(2036, 1, 2, 3, 4, 5, 123456000, time.UTC)
	at4 := time.Date(2036, 1, 3, 12, 0, 0, 0, time.UTC)
	req1, req2 := "req-1", "req-2"
	id1 := insertUsage(at1, user1, dept1, "personal", model, 100, 20, 5, "0.100000", "0.200000", true, &req1)
	id2 := insertUsage(at2, user1b, dept1, "build", model, 10, 2, 0, "0.000001", "0.000001", true, &req2)
	id3 := insertUsage(at2, user2, dept2, "data", model, 1, 0, 0, "0.000000", "0.000000", false, nil)
	id4 := insertUsage(at4, user1, dept1, "skill", evilModel, 7, 3, 1, "0.500000", "0.600000", true, &evilReq)
	// 同一 at、不同 id 的行，CSV 必须按 at ASC, id ASC 稳定排序
	if id2 >= id3 {
		t.Fatalf("测试前提：id2 < id3，得到 %d / %d", id2, id3)
	}

	export := func(args map[string]any) map[string]any {
		t.Helper()
		return e.mustInvoke(t, e.admin, "platform.billing.usage.export", args)
	}
	baseArgs := map[string]any{
		"from": "2036-01-01T00:00:00Z", "to": "2036-01-04T00:00:00Z", "modelId": model,
	}

	// 1) 范围与过滤：3 条，按 at ASC, id ASC
	out := export(baseArgs)
	csvText := out["csv"].(string)
	if out["rows"].(float64) != 3 {
		t.Fatalf("rows = %v，want 3", out["rows"])
	}
	if out["bytes"].(float64) != float64(len(csvText)) {
		t.Fatalf("bytes = %v，want %d", out["bytes"], len(csvText))
	}
	if out["sha256"].(string) != billingSHA256Hex(csvText) {
		t.Fatalf("sha256 = %v，want %s", out["sha256"], billingSHA256Hex(csvText))
	}
	table := billingParseCSV(t, csvText)
	if len(table) != 4 || strings.Join(table[0], ",") != billingExportHeader {
		t.Fatalf("CSV 表头/行数不符:\n%s", csvText)
	}
	wantRow := func(got []string, id int64, at string, user, dept uuid.UUID, purpose string, inTok, outTok, cacheTok int64, cost, reserved, settled, req string) {
		t.Helper()
		want := []string{strconv.FormatInt(id, 10), at, user.String(), dept.String(), "", "", "", purpose, model,
			strconv.FormatInt(inTok, 10), strconv.FormatInt(outTok, 10), strconv.FormatInt(cacheTok, 10), cost, reserved, "CNY", settled, "false", req}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("CSV 行不符:\n got=%v\nwant=%v", got, want)
		}
	}
	wantRow(table[1], id1, "2036-01-01T00:00:00.000000Z", user1, dept1, "personal", 100, 20, 5, "0.100000", "0.200000", "true", req1)
	wantRow(table[2], id2, "2036-01-02T03:04:05.123456Z", user1b, dept1, "build", 10, 2, 0, "0.000001", "0.000001", "true", req2)
	wantRow(table[3], id3, "2036-01-02T03:04:05.123456Z", user2, dept2, "data", 1, 0, 0, "0.000000", "0.000000", "false", "")

	// 2) 过滤条件：userId / departmentId / purpose 及组合
	onlyUser1 := export(map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": model, "userId": user1.String()})
	if onlyUser1["rows"].(float64) != 1 || !strings.Contains(onlyUser1["csv"].(string), strconv.FormatInt(id1, 10)+",") {
		t.Fatalf("userId 过滤结果不符: %v", onlyUser1["rows"])
	}
	onlyDept2 := export(map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": model, "departmentId": dept2.String()})
	if onlyDept2["rows"].(float64) != 1 || billingParseCSV(t, onlyDept2["csv"].(string))[1][0] != strconv.FormatInt(id3, 10) {
		t.Fatalf("departmentId 过滤结果不符: %v", onlyDept2["rows"])
	}
	onlyBuild := export(map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": model, "purpose": "build"})
	if onlyBuild["rows"].(float64) != 1 || billingParseCSV(t, onlyBuild["csv"].(string))[1][0] != strconv.FormatInt(id2, 10) {
		t.Fatalf("purpose 过滤结果不符: %v", onlyBuild["rows"])
	}
	combo := export(map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": model,
		"userId": user1b.String(), "departmentId": dept1.String(), "purpose": "build"})
	if combo["rows"].(float64) != 1 || billingParseCSV(t, combo["csv"].(string))[1][0] != strconv.FormatInt(id2, 10) {
		t.Fatalf("组合过滤结果不符: %v", combo["rows"])
	}

	// 3) CSV 注入防护：模型名以 = 开头、请求 ID 以 + 开头，解析后的字段带单引号前缀；原始 CSV 中不得出现未防护的公式单元格。
	evil := export(map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": evilModel})
	evilCSV := evil["csv"].(string)
	evilRows := billingParseCSV(t, evilCSV)
	if len(evilRows) != 2 || evilRows[1][0] != strconv.FormatInt(id4, 10) || evilRows[1][8] != "'"+evilModel || evilRows[1][17] != "'"+evilReq {
		t.Fatalf("CSV 注入防护不符:\n got=%q\nwant id=%d model=%q req=%q", evilRows, id4, "'"+evilModel, "'"+evilReq)
	}
	// 逗号/引号由 encoding/csv 正确转义，解析后仍是原值（加单引号前缀）
	if billingParseCSV(t, evilCSV)[1][8] != "'"+evilModel {
		t.Fatalf("含逗号的模型名未被正确转义/解析: %q", billingParseCSV(t, evilCSV)[1][8])
	}

	// 4) 空结果：仅表头，rows=0
	empty := export(map[string]any{"from": "2035-11-01T00:00:00Z", "to": "2035-11-02T00:00:00Z"})
	if empty["rows"].(float64) != 0 || empty["csv"].(string) != billingExportHeader+"\n" || empty["bytes"].(float64) != float64(len(billingExportHeader)+1) {
		t.Fatalf("空导出不符: %v", empty)
	}

	// 5) 校验：时间范围与上限
	_, err := e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{"from": "2036-01-02T00:00:00Z", "to": "2036-01-02T00:00:00Z"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{"from": "2026-01-01T00:00:00Z", "to": "2026-04-04T00:00:01Z"})
	wantCode(t, err, contract.CodeValidationFailed)
	// 恰好 93 天允许
	if _, err := e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{"from": "2026-01-01T00:00:00Z", "to": "2026-04-04T00:00:00Z"}); err != nil {
		t.Fatalf("恰好 93 天的导出应允许: %v", err)
	}
	// purpose 非法由 schema 拒绝
	_, err = e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "purpose": "bogus"})
	wantCode(t, err, contract.CodeInvalidInput)

	// 行数上限：超过 MaxBillingUsageExportRows 时明确报错，不静默截断
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.usage_record
(at, user_id, department_id, purpose, model_id, cost, reserved, settled, currency, price_snapshot)
SELECT $1::timestamptz + (g || ' seconds')::interval, $2, $3, 'personal', $4, 0.000001, 0.000001, true, 'CNY', '{}'::jsonb
FROM generate_series(1, $5) AS g`, "2035-06-01T00:00:00Z", user1, dept1, capModel, MaxBillingUsageExportRows+1)
		return err
	})
	_, err = e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{
		"from": "2035-06-01T00:00:00Z", "to": "2035-06-02T00:00:00Z", "modelId": capModel,
	})
	wantCode(t, err, contract.CodeValidationFailed)

	// 6) 权限：仅 platform_admin；普通用户与分级管理员均 forbidden
	_, err = e.invoke(t, principal(user1), "platform.billing.usage.export", baseArgs)
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, principal(orgAdmin), "platform.billing.usage.export", baseArgs)
	wantCode(t, err, contract.CodeForbidden)

	// 7) 审计：成功导出写 platform.audit（args 带查询条件，result_summary 带 rows/bytes/sha256，不保存 CSV 正文）
	var argsText, summaryText string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args::text, result_summary::text FROM platform.audit
WHERE capability_id = 'platform.billing.usage.export' AND user_id = $1 AND outcome = 'ok' AND result_summary->>'sha256' = $2
ORDER BY at DESC LIMIT 1`, e.admin.UserID, out["sha256"]).Scan(&argsText, &summaryText)
	})
	for _, want := range []string{`"modelId"`, model, `"from"`, `"to"`} {
		if !strings.Contains(argsText, want) {
			t.Fatalf("导出审计 args 缺少 %q: %s", want, argsText)
		}
	}
	for _, want := range []string{`"rows": 3`, `"bytes"`, `"sha256"`, out["sha256"].(string)} {
		if !strings.Contains(summaryText, want) {
			t.Fatalf("导出审计 result_summary 缺少 %q: %s", want, summaryText)
		}
	}
	if strings.Contains(summaryText, `"csv"`) || strings.Contains(summaryText, billingExportHeader) {
		t.Fatalf("审计 result_summary 不应包含 CSV 正文: %s", summaryText)
	}

	// 8) 幂等：相同 idempotency_key + 相同参数返回第一次结果，不新增审计；不同参数复用同一键报错
	idemKey := uniq("exp-idem")
	idemArgs := map[string]any{"from": baseArgs["from"], "to": baseArgs["to"], "modelId": model, "idempotency_key": idemKey}
	res1, err := e.invoke(t, e.admin, "platform.billing.usage.export", idemArgs)
	if err != nil {
		t.Fatal(err)
	}
	first := mustJSON(t, res1.Value)
	auditBefore := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.billing.usage.export'`)
	res2, err := e.invoke(t, e.admin, "platform.billing.usage.export", idemArgs)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Replayed {
		t.Fatal("相同 idempotency_key 的重复导出应重放")
	}
	second := mustJSON(t, res2.Value)
	if second["sha256"] != first["sha256"] || second["csv"] != first["csv"] || second["rows"] != first["rows"] || second["bytes"] != first["bytes"] {
		t.Fatalf("重放结果不一致: first=%v second=%v", first["sha256"], second["sha256"])
	}
	if auditAfter := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.billing.usage.export'`); auditAfter != auditBefore {
		t.Fatalf("幂等重放不应新增审计: before=%d after=%d", auditBefore, auditAfter)
	}
	_, err = e.invoke(t, e.admin, "platform.billing.usage.export", map[string]any{
		"from": "2035-11-01T00:00:00Z", "to": "2035-11-02T00:00:00Z", "modelId": model, "idempotency_key": idemKey,
	})
	wantCode(t, err, contract.CodeInvalidInput)
}

// ---- 账期与结转（carry_over） ----

// billingUniqueMonth 返回测试专用的独立账期（4000 年起的奇数月）：每个场景独占一个账期及其上一个月，
// 避免与其它测试或重复运行冲突（billing_account / billing_ledger 不提供 DELETE 权限，测试不做删除清理）。
func billingUniqueMonth() time.Time {
	n := seq.Add(1)
	return time.Date(4000+int(n/6), time.Month((n%6)*2+1), 1, 0, 0, 0, 0, time.UTC)
}

// billingEnsureAuditPartitions 为测试使用的假时钟（未来月份）补建 platform.audit 月分区：
// bootstrap 只预建当前月与未来 3 个月，而计费收尾测试使用未来账期以隔离共享测试库。
func (e *testEnv) billingEnsureAuditPartitions(t *testing.T, at time.Time) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.env.SuperuserDSN)
	if err != nil {
		t.Fatalf("连接超级用户: %v", err)
	}
	defer conn.Close(ctx)
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return store.EnsureMonthlyPartitions(ctx, tx, store.PlatformSchema, "audit", at, 1)
	}); err != nil {
		t.Fatalf("创建审计分区: %v", err)
	}
}

func (e *testEnv) billingSetCarryOverLimit(t *testing.T, v string) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, SettingBillingCarryOverLimit, v)
		return err
	})
}

func (e *testEnv) billingReserveCall(t *testing.T, in BillingReserveInput) (*BillingReservation, error) {
	t.Helper()
	var res *BillingReservation
	err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		res, err = e.svc.BillingReserve(ctx, tx, in)
		return err
	})
	if err != nil {
		err = e.svc.WriteBillingReserveRejectionAudit(context.Background(), err)
	}
	return res, err
}

func (e *testEnv) billingSettleCall(t *testing.T, r *BillingReservation, u BillingUsage) error {
	t.Helper()
	return store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return e.svc.BillingSettle(ctx, tx, r, u)
	})
}

func (e *testEnv) billingAccountValues(t *testing.T, accountID uuid.UUID) string {
	t.Helper()
	return e.billingScalar(t, `SELECT budget::text || '|' || used::text || '|' || carry_over::text FROM platform.billing_account WHERE id = $1`, accountID)
}

// TestBillingCarryOverFormulaAndIdempotency：结转公式（含上期 carry_over）、上限、默认不结转、非 org 不结转、写流水与幂等。
func TestBillingCarryOverFormulaAndIdempotency(t *testing.T) {
	now := time.Date(2030, 2, 1, 0, 10, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingCarryOverLimit)
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingDeploymentID(t)

	// 场景 1：剩余 80、cap 50 → carry 50；部门/用户 carry_over 恒为 0；幂等。
	e.billingSetCarryOverLimit(t, "50")
	m1 := billingUniqueMonth()
	prev1 := m1.AddDate(0, -1, 0)
	dept := e.seedBillingDept(t, uniq("carry_d"))
	user := e.seedUser(t, uniq("carry_u"))
	orgPrev := e.billingSeedAccount(t, "org", orgID, prev1.Format("2006-01-02"), "100", "30", "10")
	deptPrev := e.billingSeedAccount(t, "department", dept, prev1.Format("2006-01-02"), "50", "20", "5")
	userPrev := e.billingSeedAccount(t, "user", user, prev1.Format("2006-01-02"), "20", "5", "7") // 用户上期 carry_over 异常非 0，新账期也必须归零

	res, err := e.svc.OpenBillingPeriod(context.Background(), m1)
	if err != nil {
		t.Fatalf("OpenBillingPeriod: %v", err)
	}
	m1Str := m1.Format("2006-01-02")
	if res.Period != m1Str || res.OrgAccounts != 1 || res.DepartmentAccounts != 1 || res.UserAccounts != 1 ||
		res.LedgerEntries != 1 || res.CarryOverMicros != 50_000_000 {
		t.Fatalf("开启账期结果不符: %+v", res)
	}
	orgNew := e.billingAccountID(t, "org", orgID, m1Str)
	deptNew := e.billingAccountID(t, "department", dept, m1Str)
	userNew := e.billingAccountID(t, "user", user, m1Str)
	// 组织新账期：budget 延续上期（ADR-196），carry_over 承接上期余额（cap 50 生效）。
	if got := e.billingAccountValues(t, orgNew); got != "100.000000|0.000000|50.000000" {
		t.Fatalf("组织新账期 = %s，want 100.000000|0.000000|50.000000", got)
	}
	// 部门/用户：复制上期 budget、used=0、carry_over 恒为 0（即使上期数据异常非 0）。
	if got := e.billingAccountValues(t, deptNew); got != "50.000000|0.000000|0.000000" {
		t.Fatalf("部门新账期 = %s，want 50.000000|0.000000|0.000000", got)
	}
	if got := e.billingAccountValues(t, userNew); got != "20.000000|0.000000|0.000000" {
		t.Fatalf("用户新账期 = %s，want 20.000000|0.000000|0.000000", got)
	}
	if got := e.billingLedgerCount(t, orgNew, "carry_over"); got != 1 {
		t.Fatalf("组织 carry_over 流水 = %d，want 1", got)
	}
	if got := e.billingScalar(t, `SELECT amount::text || '|' || actor::text FROM platform.billing_ledger WHERE account_id = $1 AND kind = 'carry_over'`, orgNew); got != "50.000000|"+contract.SystemUserID.String() {
		t.Fatalf("carry_over 流水金额/操作人 = %s", got)
	}
	if got := e.billingLedgerCount(t, deptNew, "carry_over"); got != 0 {
		t.Fatalf("部门不应有 carry_over 流水，得到 %d", got)
	}
	if got := e.billingLedgerCount(t, userNew, "carry_over"); got != 0 {
		t.Fatalf("用户不应有 carry_over 流水，得到 %d", got)
	}
	// 上期账户保持不变
	for id, want := range map[uuid.UUID]string{orgPrev: "100.000000|30.000000|10.000000", deptPrev: "50.000000|20.000000|5.000000", userPrev: "20.000000|5.000000|7.000000"} {
		if got := e.billingAccountValues(t, id); got != want {
			t.Fatalf("上期账户 %s 被修改: %s，want %s", id, got, want)
		}
	}
	// 幂等：再次开启不新增流水/行、不改变金额，结果计数为 0。
	res2, err := e.svc.OpenBillingPeriod(context.Background(), m1)
	if err != nil {
		t.Fatalf("重复 OpenBillingPeriod: %v", err)
	}
	if res2.Period != m1Str || res2.OrgAccounts != 0 || res2.DepartmentAccounts != 0 || res2.UserAccounts != 0 || res2.LedgerEntries != 0 || res2.CarryOverMicros != 0 {
		t.Fatalf("重复开启账期应幂等（无变更）: %+v", res2)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.billing_account WHERE period = $1::date`, m1Str); got != 3 {
		t.Fatalf("新账期账户数 = %d，want 3", got)
	}
	if got := e.billingLedgerCount(t, orgNew, "carry_over"); got != 1 {
		t.Fatalf("重复开启后 carry_over 流水 = %d，want 1", got)
	}
	if got := e.billingAccountValues(t, orgNew); got != "100.000000|0.000000|50.000000" {
		t.Fatalf("重复开启后组织新账期 = %s", got)
	}

	// 场景 2：cap=0（默认不结转）→ carry_over=0，仍写金额为 0 的 carry_over 流水作为已结转标记。
	e.billingSetCarryOverLimit(t, "0")
	m2 := billingUniqueMonth()
	prev2 := m2.AddDate(0, -1, 0)
	dept2 := e.seedBillingDept(t, uniq("carry_d2"))
	user2 := e.seedUser(t, uniq("carry_u2"))
	e.billingSeedAccount(t, "org", orgID, prev2.Format("2006-01-02"), "100", "0", "0")
	e.billingSeedAccount(t, "department", dept2, prev2.Format("2006-01-02"), "30", "10", "0")
	e.billingSeedAccount(t, "user", user2, prev2.Format("2006-01-02"), "10", "2", "0")
	res, err = e.svc.OpenBillingPeriod(context.Background(), m2)
	if err != nil {
		t.Fatalf("OpenBillingPeriod(cap=0): %v", err)
	}
	m2Str := m2.Format("2006-01-02")
	if res.OrgAccounts != 1 || res.LedgerEntries != 1 || res.CarryOverMicros != 0 {
		t.Fatalf("cap=0 开启结果不符: %+v", res)
	}
	orgNew2 := e.billingAccountID(t, "org", orgID, m2Str)
	if got := e.billingAccountValues(t, orgNew2); got != "100.000000|0.000000|0.000000" {
		t.Fatalf("cap=0 组织新账期 = %s", got)
	}
	if got := e.billingScalar(t, `SELECT amount::text FROM platform.billing_ledger WHERE account_id = $1 AND kind = 'carry_over'`, orgNew2); got != "0.000000" {
		t.Fatalf("cap=0 应写金额为 0 的 carry_over 流水，得到 %q", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "department", dept2, m2Str)); got != "30.000000|0.000000|0.000000" {
		t.Fatalf("cap=0 部门新账期 = %s", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "user", user2, m2Str)); got != "10.000000|0.000000|0.000000" {
		t.Fatalf("cap=0 用户新账期 = %s", got)
	}

	// 场景 3：上期超支（used > budget + carry_over）→ 剩余为负，carry_over=0。
	e.billingSetCarryOverLimit(t, "100")
	m3 := billingUniqueMonth()
	prev3 := m3.AddDate(0, -1, 0)
	e.billingSeedAccount(t, "org", orgID, prev3.Format("2006-01-02"), "10", "20", "0")
	res, err = e.svc.OpenBillingPeriod(context.Background(), m3)
	if err != nil {
		t.Fatalf("OpenBillingPeriod(negative): %v", err)
	}
	if res.CarryOverMicros != 0 || res.LedgerEntries != 1 {
		t.Fatalf("上期超支结转结果不符: %+v", res)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "org", orgID, m3.Format("2006-01-02"))); got != "10.000000|0.000000|0.000000" {
		t.Fatalf("上期超支组织新账期 = %s", got)
	}
}

// TestBillingCarryOverPresetBudgetAndCopy：预置新账期预算不被覆盖；未预置的部门/用户复制上期 budget；
// 无上期账户时不创建任何行；set_budget 保留已结转的 carry_over。
func TestBillingCarryOverPresetBudgetAndCopy(t *testing.T) {
	now := time.Date(2030, 3, 1, 0, 10, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingCarryOverLimit)
	e.billingEnsureAuditPartitions(t, now)
	e.billingSetCarryOverLimit(t, "1000")
	orgID := e.billingDeploymentID(t)

	m := billingUniqueMonth()
	prev := m.AddDate(0, -1, 0)
	mStr := m.Format("2006-01-02")
	dept := e.seedBillingDept(t, uniq("carry_pd"))
	user := e.seedUser(t, uniq("carry_pu"))
	e.billingSeedAccount(t, "org", orgID, prev.Format("2006-01-02"), "100", "20", "0") // 剩余 80
	e.billingSeedAccount(t, "department", dept, prev.Format("2006-01-02"), "50", "0", "0")
	e.billingSeedAccount(t, "user", user, prev.Format("2006-01-02"), "40", "0", "0")
	// 另一个用户的新账期行已存在但 carry_over 异常非 0：开启时应归零且保留预算。
	userReset := e.seedUser(t, uniq("carry_pr"))
	e.billingSeedAccount(t, "user", userReset, prev.Format("2006-01-02"), "15", "0", "0")
	e.billingSeedAccount(t, "user", userReset, mStr, "15", "0", "5")
	// 月初之前管理员已预置新账期预算：组织 200、部门 77（用户未预置）。
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": orgID.String(), "period": mStr, "budget": 200})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": mStr, "budget": 77})

	res, err := e.svc.OpenBillingPeriod(context.Background(), m)
	if err != nil {
		t.Fatalf("OpenBillingPeriod: %v", err)
	}
	// 组织已存在行：只补 carry_over（算作本次应用结转的 org 账户）；部门已存在行不新建；用户新建复制上期 budget。
	if res.OrgAccounts != 1 || res.DepartmentAccounts != 0 || res.UserAccounts != 1 || res.CarryOverMicros != 80_000_000 || res.LedgerEntries != 1 {
		t.Fatalf("预置预算场景结果不符: %+v", res)
	}
	orgNew := e.billingAccountID(t, "org", orgID, mStr)
	if got := e.billingAccountValues(t, orgNew); got != "200.000000|0.000000|80.000000" {
		t.Fatalf("组织新账期 = %s，want 200.000000|0.000000|80.000000（预算保留、carry 80）", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "department", dept, mStr)); got != "77.000000|0.000000|0.000000" {
		t.Fatalf("部门新账期 = %s，want 77.000000|0.000000|0.000000（预置预算不被覆盖）", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "user", user, mStr)); got != "40.000000|0.000000|0.000000" {
		t.Fatalf("用户新账期 = %s，want 40.000000|0.000000|0.000000（复制上期预算）", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "user", userReset, mStr)); got != "15.000000|0.000000|0.000000" {
		t.Fatalf("已有用户新账期 = %s，want 15.000000|0.000000|0.000000（carry_over 归零、预算保留）", got)
	}
	// set_budget 后再改预算：carry_over 保留。
	after := e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "org", "ownerId": orgID.String(), "period": mStr, "budget": 300})
	if after["budget"].(float64) != 300 || after["carryOver"].(float64) != 80 {
		t.Fatalf("改预算后应保留 carryOver=80: %v", after)
	}
	if got := e.billingAccountValues(t, orgNew); got != "300.000000|0.000000|80.000000" {
		t.Fatalf("改预算后组织新账期 = %s", got)
	}
	// 幂等：再次开启不重复结转、不改预置预算。
	res2, err := e.svc.OpenBillingPeriod(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	if res2.OrgAccounts != 0 || res2.DepartmentAccounts != 0 || res2.UserAccounts != 0 || res2.LedgerEntries != 0 {
		t.Fatalf("重复开启应无变更: %+v", res2)
	}
	if got := e.billingAccountValues(t, orgNew); got != "300.000000|0.000000|80.000000" {
		t.Fatalf("重复开启后组织新账期 = %s", got)
	}

	// 无上期账户：不创建任何行、结果为 0。
	empty := billingUniqueMonth()
	res3, err := e.svc.OpenBillingPeriod(context.Background(), empty)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Period != empty.Format("2006-01-02") || res3.OrgAccounts != 0 || res3.DepartmentAccounts != 0 || res3.UserAccounts != 0 || res3.LedgerEntries != 0 {
		t.Fatalf("无上期账户时应无变更: %+v", res3)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_account WHERE period = $1::date`, empty.Format("2006-01-02")); n != 0 {
		t.Fatalf("无上期账户时不应创建账期行，得到 %d", n)
	}
}

// TestBillingCarryOverUsableAndOverdraft：org 的 carry_over 计入可用额度（预扣/透支/80% 告警），
// 但部门/用户不使用 carry_over；org_admin 设置部门预算不能超过组织预算+结转。
func TestBillingCarryOverUsableAndOverdraft(t *testing.T) {
	m := billingUniqueMonth()
	prev := m.AddDate(0, -1, 0)
	now := m.AddDate(0, 0, 9) // 账期内第 10 天
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingCarryOverLimit)
	e.billingEnsureAuditPartitions(t, now)
	e.billingSetCarryOverLimit(t, "10") // 组织上期剩余 10，cap 10 → carry_over 10
	orgID := e.billingDeploymentID(t)

	dept := e.seedBillingDept(t, uniq("carry_ud"))
	dept2 := e.seedBillingDept(t, uniq("carry_ud2"))
	user := e.seedUser(t, uniq("carry_uu"))
	orgAdmin := e.seedUser(t, uniq("carry_oa"))
	e.billingAddUserDept(t, user, dept)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept2)
		return err
	})
	e.billingSeedAccount(t, "org", orgID, prev.Format("2006-01-02"), "10", "0", "0")
	e.billingSeedAccount(t, "department", dept, prev.Format("2006-01-02"), "100", "0", "0")
	e.billingSeedAccount(t, "department", dept2, prev.Format("2006-01-02"), "100", "0", "0")
	e.billingSeedAccount(t, "user", user, prev.Format("2006-01-02"), "100", "0", "0")
	mStr := m.Format("2006-01-02")

	if _, err := e.svc.OpenBillingPeriod(context.Background(), m); err != nil {
		t.Fatalf("OpenBillingPeriod: %v", err)
	}
	orgAcct := e.billingAccountID(t, "org", orgID, mStr)
	deptAcct := e.billingAccountID(t, "department", dept, mStr)
	userAcct := e.billingAccountID(t, "user", user, mStr)
	// 组织预算延续上期（ADR-196）；本用例考察「只靠结转余额」的可用额度，管理员把当期预算调为 0。
	e.exec(t, `UPDATE platform.billing_account SET budget = 0 WHERE id = $1`, orgAcct)
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	if got := e.billingAccountValues(t, orgAcct); got != "0.000000|0.000000|10.000000" {
		t.Fatalf("组织新账期 = %s", got)
	}

	// 预扣金额 11 > 组织可用额度（budget 0 + carry 10）→ 拒绝（即使部门/用户预算充足）
	_, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: "no-such-model", EstimateMicros: 1})
	wantCode(t, err, contract.CodePriceMissing)
	model := uniq("carry_price")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	_, err = e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 11_000_000})
	wantCode(t, err, contract.CodeBudgetExceeded)
	if got := e.billingAccountValues(t, orgAcct); got != "0.000000|0.000000|10.000000" {
		t.Fatalf("被拒后组织账户应回滚: %s", got)
	}
	if got := e.billingAccountValues(t, deptAcct); got != "100.000000|0.000000|0.000000" {
		t.Fatalf("被拒后部门账户应回滚: %s", got)
	}

	// 分级管理员设置部门预算：不能超过组织预算+结转（0+10=10），因此 11 拒绝、8 允许（8 也低于原 100，满足只能调低）。
	pOA := principal(orgAdmin)
	_, err = e.invoke(t, pOA, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept2.String(), "period": mStr, "budget": 11})
	wantCode(t, err, contract.CodeForbidden)
	lowered := e.mustInvoke(t, pOA, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept2.String(), "period": mStr, "budget": 8})
	if lowered["budget"].(float64) != 8 {
		t.Fatalf("org_admin 应可把部门预算降到 8: %v", lowered)
	}

	// 预扣 1（≤ carry 10）：成功；结算实际 15（7.5M 输入 token × 2 CNY/Mtok）→ 组织 used=15、limit=10 → 透支 5。
	r, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 1_000_000})
	if err != nil {
		t.Fatalf("使用 carry_over 的预扣应成功: %v", err)
	}
	if got := e.billingAccountValues(t, orgAcct); got != "0.000000|1.000000|10.000000" {
		t.Fatalf("预扣后组织账户 = %s", got)
	}
	if err := e.billingSettleCall(t, r, BillingUsage{InputTokens: 7_500_000}); err != nil {
		t.Fatalf("结算: %v", err)
	}
	if got := e.billingAccountValues(t, orgAcct); got != "0.000000|15.000000|10.000000" {
		t.Fatalf("结算后组织账户 = %s", got)
	}
	if got := e.billingAccountValues(t, deptAcct); got != "100.000000|15.000000|0.000000" {
		t.Fatalf("结算后部门账户 = %s", got)
	}
	if got := e.billingAccountValues(t, userAcct); got != "100.000000|15.000000|0.000000" {
		t.Fatalf("结算后用户账户 = %s", got)
	}
	// 只有组织账户透支 5（部门/用户 limit 100 未超）
	if got := e.billingScalar(t, `SELECT amount::text FROM platform.billing_ledger WHERE account_id = $1 AND kind = 'overdraft'`, orgAcct); got != "5.000000" {
		t.Fatalf("组织透支流水 = %s，want 5.000000", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = ANY($1::uuid[]) AND kind = 'overdraft'`, []uuid.UUID{deptAcct, userAcct}); n != 0 {
		t.Fatalf("部门/用户不应透支，得到 %d 条", n)
	}
	// 80% 告警按 budget+carry_over = 10 的 80%（8）判断：used 15 触发，写入 alert_80_at。
	if got := e.billingScalar(t, `SELECT (alert_80_at IS NOT NULL)::text FROM platform.billing_account WHERE id = $1`, orgAcct); got != "true" {
		t.Fatalf("组织账户应按 budget+carry_over 触发 80%% 告警，alert_80_at 标记 = %s", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_daily WHERE user_id = $1 AND day = $2::date AND used = 15`, user, now.Format("2006-01-02")); n != 1 {
		t.Fatalf("日用量应为 15，得到 %d", n)
	}
}

// ---- 超时预扣回收 ----

func (e *testEnv) billingUsageState(t *testing.T, recordID int64) string {
	t.Helper()
	return e.billingScalar(t, `SELECT settled::text || '|' || cost::text || '|' || reserved::text || '|' ||
  COALESCE(price_snapshot->>'reclaimed', '') || '|' || COALESCE(price_snapshot->>'modelId', '')
FROM platform.usage_record WHERE id = $1`, recordID)
}

func (e *testEnv) billingReclaimAuditCount(t *testing.T, userID uuid.UUID) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.billing.reclaim' AND outcome = 'ok' AND args->>'userId' = $1`, userID.String())
}

// TestBillingReclaimExpiredReservations：超时未结算预扣回滚三层账户与日限额、置回收标记、不删记录/流水、写审计、幂等、
// 与结算互斥（回收后结算返回 conflict；已结算/未超时的不回收）。
func TestBillingReclaimExpiredReservations(t *testing.T) {
	m := billingUniqueMonth()
	now := m.AddDate(0, 0, 9).Add(10 * time.Hour)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingUserDailyLimit)
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingDeploymentID(t)
	dept := e.seedBillingDept(t, uniq("rec_d"))
	user := e.seedUser(t, uniq("rec_u"))
	e.billingAddUserDept(t, user, dept)
	mStr := m.Format("2006-01-02")
	orgAcct := e.billingSeedAccount(t, "org", orgID, mStr, "1000", "0", "0")
	deptAcct := e.billingSeedAccount(t, "department", dept, mStr, "1000", "0", "0")
	userAcct := e.billingSeedAccount(t, "user", user, mStr, "1000", "0", "0")
	model := uniq("rec_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})

	// 一条没有账户的历史/异常未结算记录（2020-01 无任何计费账户）：回收应跳过缺失层、标记回收并记录 missingAccounts，不阻塞整批。
	orphanUser := e.seedUser(t, uniq("rec_orphan"))
	var orphanID int64
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, purpose, model_id, reserved, settled, currency, price_snapshot)
VALUES ('2020-01-01T00:00:00Z', $1, 'personal', $2, 0.5, false, 'CNY', $3::jsonb) RETURNING id`,
			orphanUser, model, fmt.Sprintf(`{"modelId":%q}`, model)).Scan(&orphanID)
	})

	T := now
	reserve := func(est int64) *BillingReservation {
		t.Helper()
		r, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: est})
		if err != nil {
			t.Fatalf("预扣 %d 失败: %v", est, err)
		}
		return r
	}
	accountsUsed := func() string {
		return e.billingAccountValues(t, orgAcct) + " ; " + e.billingAccountValues(t, deptAcct) + " ; " + e.billingAccountValues(t, userAcct)
	}
	dailyUsed := func() string {
		return e.billingScalar(t, `SELECT used::text FROM platform.billing_daily WHERE user_id = $1 AND day = $2::date`, user, T.Format("2006-01-02"))
	}

	// T：r1 预扣 1.0（将超时）、r2 预扣 0.5 并结算实际 0.4（已结算不回收）
	r1 := reserve(1_000_000)
	r2 := reserve(500_000)
	if err := e.billingSettleCall(t, r2, BillingUsage{InputTokens: 200_000}); err != nil {
		t.Fatalf("结算 r2: %v", err)
	}
	// T+90m：r4 预扣 0.25（回收 T+2h 时未超时）
	now = T.Add(90 * time.Minute)
	r4 := reserve(250_000)
	if got := accountsUsed(); got != "1000.000000|1.650000|0.000000 ; 1000.000000|1.650000|0.000000 ; 1000.000000|1.650000|0.000000" {
		t.Fatalf("回收前账户 used 不符: %s", got)
	}
	if got := dailyUsed(); got != "1.650000" {
		t.Fatalf("回收前日用量 = %s，want 1.650000", got)
	}
	ledgerBefore := e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = ANY($1::uuid[])`, []uuid.UUID{orgAcct, deptAcct, userAcct})

	// T+2h：先显式给 3 小时阈值 → r1（2 小时前）未超时、不回收；无账户的旧记录已超时，应被回收并记录 missingAccounts。
	now = T.Add(2 * time.Hour)
	recTimeout, err := e.svc.ReclaimExpiredReservations(context.Background(), 3*time.Hour)
	if err != nil {
		t.Fatalf("按 3 小时阈值回收: %v", err)
	}
	if slices.Contains(recTimeout.UsageRecordIDs, r1.UsageRecordID) || slices.Contains(recTimeout.UsageRecordIDs, r4.UsageRecordID) || slices.Contains(recTimeout.UsageRecordIDs, r2.UsageRecordID) {
		t.Fatalf("3 小时阈值下 r1/r4/r2 都不应被回收: %+v", recTimeout)
	}
	if got := e.billingUsageState(t, r1.UsageRecordID); got != "false|0.000000|1.000000||"+model {
		t.Fatalf("3 小时阈值下 r1 应保持未结算: %s", got)
	}
	if got := e.billingUsageState(t, orphanID); got != "true|0.000000|0.500000|true|"+model {
		t.Fatalf("无账户旧记录应被标记回收: %s", got)
	}
	var orphanArgs, orphanSum string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args::text, result_summary::text FROM platform.audit
WHERE capability_id = 'platform.billing.reclaim' AND outcome = 'ok' AND args->>'userId' = $1`, orphanUser.String()).Scan(&orphanArgs, &orphanSum)
	})
	for _, want := range []string{`"missingAccounts"`, `"org"`, `"user"`, `"usageRecordId"`} {
		if !strings.Contains(orphanArgs, want) {
			t.Fatalf("无账户回收审计 args 缺少 %q: %s", want, orphanArgs)
		}
	}
	if strings.Contains(orphanArgs, "orgAccountId") || strings.Contains(orphanArgs, "userAccountId") || strings.Contains(orphanArgs, "departmentAccountId") {
		t.Fatalf("无账户回收审计不应带账户 ID: %s", orphanArgs)
	}
	if !strings.Contains(orphanSum, `"accounts": []`) || !strings.Contains(orphanSum, `"missingAccounts"`) {
		t.Fatalf("无账户回收审计 summary 不符: %s", orphanSum)
	}
	if got := e.billingReclaimAuditCount(t, orphanUser); got != 1 {
		t.Fatalf("无账户回收审计数 = %d，want 1", got)
	}

	// T+2h：默认阈值 1 小时 → 仅 r1 超时；r4（30 分钟前）与 r2（已结算）不回收；无账户旧记录已在上一轮回收。
	rec, err := e.svc.ReclaimExpiredReservations(context.Background(), 0)
	if err != nil {
		t.Fatalf("回收: %v", err)
	}
	// 注意：ReclaimExpiredReservations 面向全库；共享测试库里其它测试可能遗留未结算的旧预扣行，因此这里按行成员断言，
	// 并单独校验与本次预扣相关的账户/记录/审计（下面的重复回收与第三轮回收可精确断言无其它行）。
	if !slices.Contains(rec.UsageRecordIDs, r1.UsageRecordID) || slices.Contains(rec.UsageRecordIDs, r4.UsageRecordID) ||
		slices.Contains(rec.UsageRecordIDs, r2.UsageRecordID) || slices.Contains(rec.UsageRecordIDs, orphanID) {
		t.Fatalf("回收结果应包含 r1、不含 r4/r2/已回收的无账户旧记录: %+v（r1=%d r2=%d r4=%d orphan=%d）", rec, r1.UsageRecordID, r2.UsageRecordID, r4.UsageRecordID, orphanID)
	}
	if got := accountsUsed(); got != "1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000" {
		t.Fatalf("回收后账户 used 不符: %s", got)
	}
	if got := dailyUsed(); got != "0.650000" {
		t.Fatalf("回收后日用量 = %s，want 0.650000", got)
	}
	// r1：settled=true、cost=0、reserved 保留、price_snapshot 带 reclaimed/reclaimedAt 标记且保留原 modelId
	if got := e.billingUsageState(t, r1.UsageRecordID); got != "true|0.000000|1.000000|true|"+model {
		t.Fatalf("r1 回收后状态 = %s", got)
	}
	if got := e.billingScalar(t, `SELECT COALESCE(price_snapshot ? 'reclaimedAt', false)::text FROM platform.usage_record WHERE id = $1`, r1.UsageRecordID); got != "true" {
		t.Fatalf("r1 应记录 reclaimedAt，得到 %s", got)
	}
	// r4 未超时：保持未结算；r2 已结算：不受影响
	if got := e.billingUsageState(t, r4.UsageRecordID); got != "false|0.000000|0.250000||"+model {
		t.Fatalf("r4 不应被回收: %s", got)
	}
	if got := e.billingUsageState(t, r2.UsageRecordID); got != "true|0.400000|0.500000||"+model {
		t.Fatalf("r2 已结算记录不应被修改: %s", got)
	}
	// 不删记录、不删/不写流水（r1、r2、r4 与无账户旧记录 4 行均保留）
	if got := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE model_id = $1`, model); got != 4 {
		t.Fatalf("usage_record 行数 = %d，want 4（不删记录，含无账户旧记录）", got)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = ANY($1::uuid[])`, []uuid.UUID{orgAcct, deptAcct, userAcct}); got != ledgerBefore {
		t.Fatalf("回收不应改动 billing_ledger: before=%d after=%d", ledgerBefore, got)
	}
	// 审计：platform.billing.reclaim / ok / system 用户；含 usageRecordId、userId、reserved、三层账户与 reclaimedAt
	if got := e.billingReclaimAuditCount(t, user); got != 1 {
		t.Fatalf("回收审计数 = %d，want 1", got)
	}
	var reclaimArgs, reclaimSum, reclaimUser, reclaimChannel string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args::text, result_summary::text, user_id::text, COALESCE(channel, '')
FROM platform.audit WHERE capability_id = 'platform.billing.reclaim' AND outcome = 'ok' AND args->>'usageRecordId' = $1`,
			strconv.FormatInt(r1.UsageRecordID, 10)).Scan(&reclaimArgs, &reclaimSum, &reclaimUser, &reclaimChannel)
	})
	if reclaimUser != contract.SystemUserID.String() || reclaimChannel != string(contract.ChannelWorkflow) {
		t.Fatalf("回收审计操作人/通道 = %s/%s，want system/workflow", reclaimUser, reclaimChannel)
	}
	for _, want := range []string{`"usageRecordId"`, `"userId"`, `"reserved": "1.000000"`, `"orgAccountId"`, `"userAccountId"`} {
		if !strings.Contains(reclaimArgs, want) {
			t.Fatalf("回收审计 args 缺少 %q: %s", want, reclaimArgs)
		}
	}
	for _, want := range []string{`"usageRecordId"`, `"reserved": "1.000000"`, `"reclaimedAt"`, `"accounts"`} {
		if !strings.Contains(reclaimSum, want) {
			t.Fatalf("回收审计 result_summary 缺少 %q: %s", want, reclaimSum)
		}
	}

	// 幂等：再次回收不再回滚、不再写审计。
	rec2, err := e.svc.ReclaimExpiredReservations(context.Background(), 0)
	if err != nil {
		t.Fatalf("重复回收: %v", err)
	}
	if rec2.Reclaimed != 0 || rec2.AmountMicros != 0 || len(rec2.UsageRecordIDs) != 0 {
		t.Fatalf("重复回收应无变更: %+v", rec2)
	}
	if got := accountsUsed(); got != "1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000" {
		t.Fatalf("重复回收后账户 used 不符: %s", got)
	}
	if got := e.billingReclaimAuditCount(t, user); got != 1 {
		t.Fatalf("重复回收后审计数 = %d，want 1", got)
	}

	// 回收后迟到的结算：conflict，不再次改动账户与记录。
	err = e.billingSettleCall(t, r1, BillingUsage{InputTokens: 1})
	wantCode(t, err, contract.CodeConflict)
	if got := accountsUsed(); got != "1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000 ; 1000.000000|0.650000|0.000000" {
		t.Fatalf("迟到结算后账户 used 不符: %s", got)
	}
	if got := e.billingUsageState(t, r1.UsageRecordID); got != "true|0.000000|1.000000|true|"+model {
		t.Fatalf("迟到结算不应改写 r1: %s", got)
	}

	// T+3h：r4 也超时 → 回收 0.25；只剩 r2 的 0.4。
	now = T.Add(3 * time.Hour)
	rec3, err := e.svc.ReclaimExpiredReservations(context.Background(), 0)
	if err != nil {
		t.Fatalf("回收 r4: %v", err)
	}
	// 此时库中已无其它未结算旧行：可精确断言本轮仅回收 r4。
	if rec3.Reclaimed != 1 || rec3.AmountMicros != 250_000 || len(rec3.UsageRecordIDs) != 1 || rec3.UsageRecordIDs[0] != r4.UsageRecordID {
		t.Fatalf("回收 r4 结果不符: %+v", rec3)
	}
	if got := accountsUsed(); got != "1000.000000|0.400000|0.000000 ; 1000.000000|0.400000|0.000000 ; 1000.000000|0.400000|0.000000" {
		t.Fatalf("回收 r4 后账户 used 不符: %s", got)
	}
	if got := dailyUsed(); got != "0.400000" {
		t.Fatalf("回收 r4 后日用量 = %s，want 0.400000", got)
	}
	if got := e.billingReclaimAuditCount(t, user); got != 2 {
		t.Fatalf("回收 r4 后审计数 = %d，want 2", got)
	}
	// 已结算的 r2 仍可保持原样
	if got := e.billingUsageState(t, r2.UsageRecordID); got != "true|0.400000|0.500000||"+model {
		t.Fatalf("r2 最终状态 = %s", got)
	}
}

// TestBillingReclaimSettleRace：同一预扣行上结算与超时回收并发执行，必须恰有一个生效（不双重回滚/不计费两次），
// 账户、日用量与用量记录保持一致。
func TestBillingReclaimSettleRace(t *testing.T) {
	m := billingUniqueMonth()
	base := m.AddDate(0, 0, 4)
	now := base
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingUserDailyLimit)
	e.billingEnsureAuditPartitions(t, base)
	orgID := e.billingDeploymentID(t)
	dept := e.seedBillingDept(t, uniq("race_d"))
	user := e.seedUser(t, uniq("race_u"))
	e.billingAddUserDept(t, user, dept)
	mStr := m.Format("2006-01-02")
	orgAcct := e.billingSeedAccount(t, "org", orgID, mStr, "1000", "0", "0")
	deptAcct := e.billingSeedAccount(t, "department", dept, mStr, "1000", "0", "0")
	userAcct := e.billingSeedAccount(t, "user", user, mStr, "1000", "0", "0")
	model := uniq("race_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})

	expectedUsed := int64(0)
	settleWins, reclaimWins := 0, 0
	for i := 0; i < 3; i++ {
		now = base.Add(time.Duration(i) * 10 * time.Hour)
		reserveDay := now.Format("2006-01-02")
		r, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 1_000_000})
		if err != nil {
			t.Fatalf("第 %d 轮预扣: %v", i, err)
		}
		now = now.Add(2 * time.Hour) // 超过默认 1 小时阈值
		var settleErr, recErr error
		var rec BillingReclaimResult
		g, gctx := run.WithContext(context.Background())
		g.Go("settle", func(ctx context.Context) error {
			settleErr = store.InTx(ctx, e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
				return e.svc.BillingSettle(ctx, tx, r, BillingUsage{InputTokens: 200_000}) // 实际 0.4
			})
			return nil
		})
		g.Go("reclaim", func(ctx context.Context) error {
			rec, recErr = e.svc.ReclaimExpiredReservations(gctx, 0)
			return nil
		})
		if err := g.Wait(); err != nil {
			t.Fatalf("第 %d 轮并发执行: %v", i, err)
		}
		if recErr != nil {
			t.Fatalf("第 %d 轮回收错误: %v", i, recErr)
		}
		switch {
		case settleErr == nil:
			// 结算先到：回收必须跳过该行（可能同时回收了其它测试遗留的旧行，但绝不包含本轮的行）
			settleWins++
			expectedUsed += 400_000
			if slices.Contains(rec.UsageRecordIDs, r.UsageRecordID) {
				t.Fatalf("第 %d 轮结算胜出时本轮行不应被回收: %+v", i, rec)
			}
			if got := e.billingUsageState(t, r.UsageRecordID); got != "true|0.400000|1.000000||"+model {
				t.Fatalf("第 %d 轮结算胜出后记录 = %s", i, got)
			}
		default:
			// 回收先到：结算必须 conflict（已超时回收）
			ce := asErr(t, settleErr)
			if ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "超时回收") {
				t.Fatalf("第 %d 轮回收胜出时结算错误不符: %s %s", i, ce.Code, ce.Message)
			}
			reclaimWins++
			if !slices.Contains(rec.UsageRecordIDs, r.UsageRecordID) {
				t.Fatalf("第 %d 轮回收胜出但未回收本轮行: %+v", i, rec)
			}
			if got := e.billingUsageState(t, r.UsageRecordID); got != "true|0.000000|1.000000|true|"+model {
				t.Fatalf("第 %d 轮回收胜出后记录 = %s", i, got)
			}
		}
		// 账户与日用量始终等于「已结算实际金额之和」，且不为负。
		want := formatBillingAmount(expectedUsed)
		wantOrg := "1000.000000|" + want + "|0.000000"
		if got := e.billingAccountValues(t, orgAcct); got != wantOrg {
			t.Fatalf("第 %d 轮组织账户 = %s，want %s", i, got, wantOrg)
		}
		if got := e.billingAccountValues(t, deptAcct); got != "1000.000000|"+want+"|0.000000" {
			t.Fatalf("第 %d 轮部门账户 = %s", i, got)
		}
		if got := e.billingAccountValues(t, userAcct); got != "1000.000000|"+want+"|0.000000" {
			t.Fatalf("第 %d 轮用户账户 = %s", i, got)
		}
		if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_daily WHERE user_id = $1 AND day = $2::date`, user, reserveDay); got != want {
			t.Fatalf("第 %d 轮日用量 = %s，want %s", i, got, want)
		}
		if n := e.count(t, `SELECT count(*) FROM platform.billing_ledger WHERE account_id = ANY($1::uuid[])`, []uuid.UUID{orgAcct, deptAcct, userAcct}); n != 0 {
			t.Fatalf("第 %d 轮不应产生流水（无透支/回收流水），得到 %d", i, n)
		}
	}
	if settleWins+reclaimWins != 3 {
		t.Fatalf("竞态结果计数不符: settle=%d reclaim=%d", settleWins, reclaimWins)
	}
	if got := e.billingReclaimAuditCount(t, user); got != reclaimWins {
		t.Fatalf("回收审计数 = %d，want %d", got, reclaimWins)
	}
}

// ---- 预扣拒绝审计（08.11.1：预算/日限额拒绝不静默） ----

// billingReserveAudit 按请求 ID 查预扣拒绝审计行（隔离同库其它调用）；返回条数与（若存在）字段。
func (e *testEnv) billingReserveAudit(t *testing.T, requestID string) (int, string, string, string, string) {
	t.Helper()
	var n int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit
WHERE capability_id = 'platform.billing.reserve' AND outcome = 'denied' AND args->>'requestId' = $1`, requestID).Scan(&n)
	})
	if n == 0 {
		return 0, "", "", "", ""
	}
	var userID, args, summary, reqCount string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT user_id::text, args::text, result_summary::text, (SELECT count(*)::text FROM platform.audit
WHERE capability_id = 'platform.billing.reserve' AND outcome = 'denied' AND args->>'requestId' = $1)
FROM platform.audit WHERE capability_id = 'platform.billing.reserve' AND outcome = 'denied' AND args->>'requestId' = $1
ORDER BY at DESC LIMIT 1`, requestID).Scan(&userID, &args, &summary, &reqCount)
	})
	return n, userID, args, summary, reqCount
}

// TestBillingReserveRejectionAudit：org / department / user 月预算 / 用户日限额 / 缺账户的拒绝都返回 budget_exceeded，
// 调用方事务回滚（账户与用量行不残留），但拒绝审计在独立事务中提交（capability_id=platform.billing.reserve，outcome=denied），
// 含 actor（user_id）、拒绝原因与目标账户。非预算拒绝（price_missing）与成功预扣不写该审计。
func TestBillingReserveRejectionAudit(t *testing.T) {
	m := billingUniqueMonth()
	now := m.AddDate(0, 0, 9).Add(10 * time.Hour)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingUserDailyLimit)
	e.billingEnsureAuditPartitions(t, now)
	orgID := e.billingDeploymentID(t)
	mStr := m.Format("2006-01-02")
	e.billingSetSetting(t, SettingBillingEnforce, "true") // 本用例验证拦截（ADR-196：默认只计量）

	deptLow := e.seedBillingDept(t, uniq("rej_dl"))
	deptOk := e.seedBillingDept(t, uniq("rej_do"))
	user1 := e.seedUser(t, uniq("rej_u1"))
	user2 := e.seedUser(t, uniq("rej_u2"))
	user3 := e.seedUser(t, uniq("rej_u3"))
	user4 := e.seedUser(t, uniq("rej_u4"))
	e.billingAddUserDept(t, user1, deptLow)
	for _, u := range []uuid.UUID{user2, user3, user4} {
		e.billingAddUserDept(t, u, deptOk)
	}
	orgAcct := e.billingSeedAccount(t, "org", orgID, mStr, "100", "0", "0")
	deptLowAcct := e.billingSeedAccount(t, "department", deptLow, mStr, "1", "0", "0")
	deptOkAcct := e.billingSeedAccount(t, "department", deptOk, mStr, "100", "0", "0")
	user1Acct := e.billingSeedAccount(t, "user", user1, mStr, "100", "0", "0")
	user2Acct := e.billingSeedAccount(t, "user", user2, mStr, "0.5", "0", "0")
	user3Acct := e.billingSeedAccount(t, "user", user3, mStr, "100", "0", "0")
	user4Acct := e.billingSeedAccount(t, "user", user4, mStr, "100", "0", "0")

	model := uniq("rej_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})
	reserve := func(user, dept uuid.UUID, est int64, req string) (*BillingReservation, error) {
		return e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, RequestID: req, EstimateMicros: est})
	}
	usedAll := func(ids ...uuid.UUID) string {
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = e.billingAccountValues(t, id)
		}
		return strings.Join(parts, " ; ")
	}
	checkAudit := func(req, wantUser string, wantReason string, wantTarget map[string]any, wantEstimate string) {
		t.Helper()
		n, user, args, summary, _ := e.billingReserveAudit(t, req)
		if n != 1 {
			t.Fatalf("请求 %s 的预扣拒绝审计数 = %d，want 1", req, n)
		}
		if user != wantUser {
			t.Fatalf("拒绝审计 actor = %s，want %s", user, wantUser)
		}
		for _, want := range []string{`"userId"`, `"purpose": "personal"`, `"modelId"`, model, `"estimate": "` + wantEstimate + `"`, `"requestId": "` + req + `"`} {
			if !strings.Contains(args, want) {
				t.Fatalf("拒绝审计 args 缺少 %q: %s", want, args)
			}
		}
		for _, want := range []string{`"reason": "` + wantReason + `"`, `"estimate": "` + wantEstimate + `"`, `"target"`, `"message"`} {
			if !strings.Contains(summary, want) {
				t.Fatalf("拒绝审计 result_summary 缺少 %q: %s", want, summary)
			}
		}
		for k, v := range wantTarget {
			wantJSON := `"` + k + `":`
			if !strings.Contains(summary, wantJSON) {
				t.Fatalf("拒绝审计 target 缺少 %s: %s", k, summary)
			}
			if v != nil && !strings.Contains(summary, fmt.Sprint(v)) {
				t.Fatalf("拒绝审计 target.%s 不含 %v: %s", k, v, summary)
			}
		}
	}

	// A) 部门预算拒绝：org 已预扣但回滚；审计记录部门目标账户。
	reqDept := uniq("req-dept")
	_, err := reserve(user1, deptLow, 2_000_000, reqDept)
	ce := asErr(t, err)
	if ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "dept" {
		t.Fatalf("部门拒绝错误不符: %s %v", ce.Code, ce.Details)
	}
	target := ce.Details["target"].(map[string]any)
	if target["ownerType"] != "department" || target["ownerId"] != deptLow || target["accountId"] != deptLowAcct || target["period"] != mStr {
		t.Fatalf("部门拒绝 target 不符: %v", target)
	}
	if got := usedAll(orgAcct, deptLowAcct, user1Acct); got != "100.000000|0.000000|0.000000 ; 1.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000" {
		t.Fatalf("部门拒绝后应整体回滚，得到: %s", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE request_id = $1`, reqDept); n != 0 {
		t.Fatalf("部门拒绝不应留下 usage_record，得到 %d", n)
	}
	checkAudit(reqDept, user1.String(), "dept", map[string]any{"ownerType": "department", "ownerId": deptLow.String(), "accountId": deptLowAcct.String(), "period": mStr}, "2.000000")

	// B) 用户月预算拒绝：org/dept 已预扣但回滚；审计记录用户目标账户。
	reqUser := uniq("req-user")
	_, err = reserve(user2, deptOk, 1_000_000, reqUser)
	ce = asErr(t, err)
	if ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "user_month" {
		t.Fatalf("用户月预算拒绝错误不符: %s %v", ce.Code, ce.Details)
	}
	target = ce.Details["target"].(map[string]any)
	if target["ownerType"] != "user" || target["ownerId"] != user2 || target["accountId"] != user2Acct {
		t.Fatalf("用户月预算拒绝 target 不符: %v", target)
	}
	if got := usedAll(orgAcct, deptOkAcct, user2Acct); got != "100.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000 ; 0.500000|0.000000|0.000000" {
		t.Fatalf("用户月预算拒绝后应整体回滚，得到: %s", got)
	}
	checkAudit(reqUser, user2.String(), "user_month", map[string]any{"ownerType": "user", "ownerId": user2.String(), "accountId": user2Acct.String()}, "1.000000")

	// C) 用户日限额拒绝：三层账户已预扣、日限额已更新后失败；全部回滚，审计记录 user 账户与 day。
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, '1'::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, SettingBillingUserDailyLimit)
		return err
	})
	reqDaily := uniq("req-daily")
	_, err = reserve(user3, deptOk, 2_000_000, reqDaily)
	ce = asErr(t, err)
	if ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "user_daily" {
		t.Fatalf("日限额拒绝错误不符: %s %v", ce.Code, ce.Details)
	}
	target = ce.Details["target"].(map[string]any)
	dayStr := now.Format("2006-01-02")
	if target["ownerType"] != "user" || target["ownerId"] != user3 || target["accountId"] != user3Acct || target["day"] != dayStr || target["period"] != mStr {
		t.Fatalf("日限额拒绝 target 不符: %v", target)
	}
	if got := usedAll(orgAcct, deptOkAcct, user3Acct); got != "100.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000" {
		t.Fatalf("日限额拒绝后应整体回滚，得到: %s", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_daily WHERE user_id = $1`, user3); n != 0 {
		t.Fatalf("日限额拒绝不应留下 billing_daily 行，得到 %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE request_id = $1`, reqDaily); n != 0 {
		t.Fatalf("日限额拒绝不应留下 usage_record，得到 %d", n)
	}
	checkAudit(reqDaily, user3.String(), "user_daily", map[string]any{"ownerType": "user", "ownerId": user3.String(), "accountId": user3Acct.String(), "day": dayStr}, "2.000000")

	// D) 组织预算拒绝：第一层就失败；审计记录组织目标账户。
	reqOrg := uniq("req-org")
	_, err = reserve(user4, deptOk, 101_000_000, reqOrg)
	ce = asErr(t, err)
	if ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "org" {
		t.Fatalf("组织预算拒绝错误不符: %s %v", ce.Code, ce.Details)
	}
	target = ce.Details["target"].(map[string]any)
	if target["ownerType"] != "org" || target["ownerId"] != orgID || target["accountId"] != orgAcct {
		t.Fatalf("组织预算拒绝 target 不符: %v", target)
	}
	if got := usedAll(orgAcct, deptOkAcct, user4Acct); got != "100.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000 ; 100.000000|0.000000|0.000000" {
		t.Fatalf("组织预算拒绝后应回滚，得到: %s", got)
	}
	checkAudit(reqOrg, user4.String(), "org", map[string]any{"ownerType": "org", "ownerId": orgID.String(), "accountId": orgAcct.String()}, "101.000000")

	// E) 未配置组织账户（缺账户）：budget_exceeded + missingAccount；审计 target 无 accountId、summary 有 missingAccount。
	mMissing := billingUniqueMonth()
	now = mMissing.AddDate(0, 0, 9).Add(10 * time.Hour)
	e.billingEnsureAuditPartitions(t, now)
	// 组织有历史账户时预扣会延续开通当期（ADR-196）；换一个从未设过预算的部署来验证「缺组织预算」。
	origDeploy := e.billingScalar(t, `SELECT value::text FROM platform.setting WHERE key = 'deployment_id'`)
	origOrg := orgID
	orgID = e.billingUseDeployment(t)
	reqMissing := uniq("req-missing")
	_, err = reserve(user4, deptOk, 1_000_000, reqMissing)
	ce = asErr(t, err)
	if ce.Code != contract.CodeBudgetExceeded || ce.Details["reason"] != "org" || ce.Details["missingAccount"] != true {
		t.Fatalf("缺账户拒绝错误不符: %s %v", ce.Code, ce.Details)
	}
	target = ce.Details["target"].(map[string]any)
	if target["ownerType"] != "org" || target["ownerId"] != orgID || target["period"] != mMissing.Format("2006-01-02") {
		t.Fatalf("缺账户 target 不符: %v", target)
	}
	if _, ok := target["accountId"]; ok {
		t.Fatalf("缺账户 target 不应带 accountId: %v", target)
	}
	_, _, _, sumMissing, _ := e.billingReserveAudit(t, reqMissing)
	if !strings.Contains(sumMissing, `"missingAccount": true`) || strings.Contains(sumMissing, `"accountId"`) {
		t.Fatalf("缺账户审计 summary 不符: %s", sumMissing)
	}

	// F) 非预算拒绝（price_missing）与成功预扣不写拒绝审计（恢复原部署）。
	e.exec(t, `UPDATE platform.setting SET value = $1::jsonb WHERE key = 'deployment_id'`, origDeploy)
	orgID = origOrg
	now = m.AddDate(0, 0, 9).Add(10 * time.Hour)
	reqPrice := uniq("req-price")
	_, err = e.billingReserveCall(t, BillingReserveInput{UserID: user1, DepartmentID: &deptLow, Purpose: "personal",
		ModelID: "missing-" + uniq("pm"), RequestID: reqPrice, EstimateMicros: 1})
	wantCode(t, err, contract.CodePriceMissing)
	if n, _, _, _, _ := e.billingReserveAudit(t, reqPrice); n != 0 {
		t.Fatalf("price_missing 不应写预扣拒绝审计，得到 %d 条", n)
	}
	reqOK := uniq("req-ok")
	r, err := reserve(user1, deptLow, 500_000, reqOK)
	if err != nil {
		t.Fatalf("成功预扣应通过: %v", err)
	}
	if r == nil || r.UsageRecordID == 0 {
		t.Fatalf("成功预扣结果: %+v", r)
	}
	if n, _, _, _, _ := e.billingReserveAudit(t, reqOK); n != 0 {
		t.Fatalf("成功预扣不应写预扣拒绝审计，得到 %d 条", n)
	}
	if got := usedAll(orgAcct, deptLowAcct, user1Acct); got != "100.000000|0.500000|0.000000 ; 1.000000|0.500000|0.000000 ; 100.000000|0.500000|0.000000" {
		t.Fatalf("成功预扣后账户 used 不符: %s", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.billing.reserve'`); n < 5 {
		t.Fatalf("预扣拒绝审计总数 = %d，至少应有 5 条", n)
	}
}

// ---- 维护入口 MaintainBilling ----

// TestBillingMaintainBilling：维护任务一次调用先回收超时预扣、再开启当前账期并结转；
// 顺序保证结转金额不受过期预扣占用影响；重复调用幂等。
func TestBillingMaintainBilling(t *testing.T) {
	m := billingUniqueMonth()
	prev := m.AddDate(0, -1, 0)
	now := prev.AddDate(0, 0, 9).Add(10 * time.Hour)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	e.isolateSettings(t, SettingBillingUserDailyLimit, SettingBillingCarryOverLimit)
	e.billingEnsureAuditPartitions(t, now)
	e.billingSetCarryOverLimit(t, "100")
	orgID := e.billingDeploymentID(t)
	orgAcctPrev := e.billingSeedAccount(t, "org", orgID, prev.Format("2006-01-02"), "100", "0", "0")
	dept := e.seedBillingDept(t, uniq("maint_d"))
	user := e.seedUser(t, uniq("maint_u"))
	e.billingAddUserDept(t, user, dept)
	deptAcctPrev := e.billingSeedAccount(t, "department", dept, prev.Format("2006-01-02"), "50", "0", "0")
	userAcctPrev := e.billingSeedAccount(t, "user", user, prev.Format("2006-01-02"), "20", "0", "0")
	model := uniq("maint_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 2, "outputPerMtok": 8})

	// 上期第 10 天预扣 1.00，之后进程“崩溃”未结算；到新账期月初时已超时。
	r, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, DepartmentID: &dept, Purpose: "personal", ModelID: model, EstimateMicros: 1_000_000})
	if err != nil {
		t.Fatalf("预扣: %v", err)
	}
	if got := e.billingAccountValues(t, orgAcctPrev); got != "100.000000|1.000000|0.000000" {
		t.Fatalf("预扣后上期组织账户 = %s", got)
	}

	now = m.Add(10 * time.Minute) // 新账期月初 00:10
	e.billingEnsureAuditPartitions(t, now)
	res, err := e.svc.MaintainBilling(context.Background())
	if err != nil {
		t.Fatalf("MaintainBilling: %v", err)
	}
	// 1) 先回收：本测试的过期预扣行必须被回收，上期账户与日限额回到 0。
	if !slices.Contains(res.Reclaim.UsageRecordIDs, r.UsageRecordID) {
		t.Fatalf("MaintainBilling 应回收过期预扣 %d: %+v", r.UsageRecordID, res.Reclaim)
	}
	if got := e.billingUsageState(t, r.UsageRecordID); got != "true|0.000000|1.000000|true|"+model {
		t.Fatalf("回收后预扣行 = %s", got)
	}
	for id, want := range map[uuid.UUID]string{
		orgAcctPrev: "100.000000|0.000000|0.000000", deptAcctPrev: "50.000000|0.000000|0.000000", userAcctPrev: "20.000000|0.000000|0.000000",
	} {
		if got := e.billingAccountValues(t, id); got != want {
			t.Fatalf("回收后上期账户 %s = %s，want %s", id, got, want)
		}
	}
	if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_daily WHERE user_id = $1 AND day = $2::date`, user, prev.AddDate(0, 0, 9).Format("2006-01-02")); got != "0.000000" {
		t.Fatalf("回收后上期日用量 = %s，want 0.000000", got)
	}
	// 2) 再开启新账期：因先回收，上期剩余 = 100 → 结转 100（若先结转会因未结算预扣只结转 99）。
	if res.Period.Period != m.Format("2006-01-02") || res.Period.OrgAccounts != 1 || res.Period.DepartmentAccounts != 1 || res.Period.UserAccounts != 1 ||
		res.Period.CarryOverMicros != 100_000_000 || res.Period.LedgerEntries != 1 {
		t.Fatalf("MaintainBilling 开启账期结果不符: %+v", res.Period)
	}
	orgAcctNew := e.billingAccountID(t, "org", orgID, m.Format("2006-01-02"))
	if got := e.billingAccountValues(t, orgAcctNew); got != "100.000000|0.000000|100.000000" { // ADR-196：组织预算延续上期
		t.Fatalf("新账期组织账户 = %s", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "department", dept, m.Format("2006-01-02"))); got != "50.000000|0.000000|0.000000" {
		t.Fatalf("新账期部门账户 = %s", got)
	}
	if got := e.billingAccountValues(t, e.billingAccountID(t, "user", user, m.Format("2006-01-02"))); got != "20.000000|0.000000|0.000000" {
		t.Fatalf("新账期用户账户 = %s", got)
	}
	// 3) 幂等：再次维护无可回收行、无新账期行/流水。
	res2, err := e.svc.MaintainBilling(context.Background())
	if err != nil {
		t.Fatalf("重复 MaintainBilling: %v", err)
	}
	if res2.Reclaim.Reclaimed != 0 || res2.Reclaim.AmountMicros != 0 || len(res2.Reclaim.UsageRecordIDs) != 0 {
		t.Fatalf("重复维护不应再回收: %+v", res2.Reclaim)
	}
	if res2.Period.OrgAccounts != 0 || res2.Period.DepartmentAccounts != 0 || res2.Period.UserAccounts != 0 || res2.Period.LedgerEntries != 0 || res2.Period.CarryOverMicros != 0 {
		t.Fatalf("重复维护不应再开启账期: %+v", res2.Period)
	}
	if got := e.billingAccountValues(t, orgAcctNew); got != "100.000000|0.000000|100.000000" {
		t.Fatalf("重复维护后新账期组织账户 = %s", got)
	}
}
