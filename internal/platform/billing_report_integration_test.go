package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 20.5.5 节 / ADR-211：platform.billing.usage.summary 聚合、可见范围、includeChildren 与 app 筛选。

type reportFixture struct {
	e                    *testEnv
	parent, child, other uuid.UUID
	u1, u2, u3, orgAdmin uuid.UUID
	model                string
	from, to             string
}

func newReportFixture(t *testing.T) *reportFixture {
	t.Helper()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	f := &reportFixture{e: e, model: uniq("rpt_m"), from: "2026-12-01T00:00:00Z", to: "2026-12-16T00:00:00Z"}
	f.parent = e.seedBillingDept(t, uniq("rpt_p"))
	f.child = e.seedBillingDept(t, uniq("rpt_c"))
	f.other = e.seedBillingDept(t, uniq("rpt_o"))
	f.u1 = e.seedUser(t, uniq("rpt_u1"))
	f.u2 = e.seedUser(t, uniq("rpt_u2"))
	f.u3 = e.seedUser(t, uniq("rpt_u3"))
	f.orgAdmin = e.seedUser(t, uniq("rpt_oa"))
	e.billingAddUserDept(t, f.u1, f.parent)
	e.billingAddUserDept(t, f.u2, f.child)
	e.billingAddUserDept(t, f.u3, f.other)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES ($1, $2, 1)`, f.parent, f.child); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, f.orgAdmin, f.parent); err != nil {
			return err
		}
		ins := func(at time.Time, u uuid.UUID, dept *uuid.UUID, app *string, purpose string, in, out int64, cost string) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.usage_record
(at, user_id, department_id, app, purpose, model_id, input_tokens, output_tokens, cost, reserved, settled, currency, price_snapshot)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, 0, true, 'CNY', '{}'::jsonb)`, at, u, dept, app, purpose, f.model, in, out, cost)
			return err
		}
		crm := "crm"
		oa := "oa"
		d14 := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		// 2026-12-14T17:00Z 在上海已是 12-15
		late := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
		steps := []error{
			ins(d14, f.u1, &f.parent, &crm, "personal", 100, 10, "1.500000"),
			ins(d14, f.u1, &f.parent, &oa, "build", 50, 5, "0.500000"),
			ins(late, f.u2, &f.child, &crm, "personal", 10, 1, "0.250000"),
			ins(d14, f.u3, &f.other, nil, "data", 1000, 100, "3.000000"),
			ins(d14, f.u3, nil, nil, "data", 1, 1, "0.000100"),
		}
		for _, err := range steps {
			if err != nil {
				return err
			}
		}
		return nil
	})
	return f
}

func (f *reportFixture) args(extra map[string]any) map[string]any {
	m := map[string]any{"from": f.from, "to": f.to, "modelId": f.model}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func summaryKeys(t *testing.T, out map[string]any) []string {
	t.Helper()
	items := out["items"].([]any)
	keys := make([]string, 0, len(items))
	for _, it := range items {
		keys = append(keys, it.(map[string]any)["key"].(string))
	}
	return keys
}

func summaryItem(t *testing.T, out map[string]any, key string) map[string]any {
	t.Helper()
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		if m["key"] == key {
			return m
		}
	}
	t.Fatalf("没有 key=%s 的分组：%v", key, out)
	return nil
}

func eqKeys(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("分组 = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("分组 = %v，期望 %v", got, want)
		}
	}
}

func TestBillingUsageSummaryGroups(t *testing.T) {
	f := newReportFixture(t)
	e := f.e
	const capID = "platform.billing.usage.summary"

	byUser := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "user"}))
	if byUser["groupBy"] != "user" || byUser["truncated"] != false {
		t.Fatalf("输出头 = %v", byUser)
	}
	// 按金额降序：u3(3.0001) > u1(2.0) > u2(0.25)
	eqKeys(t, summaryKeys(t, byUser), f.u3.String(), f.u1.String(), f.u2.String())
	u1 := summaryItem(t, byUser, f.u1.String())
	if u1["calls"].(float64) != 2 || u1["inputTokens"].(float64) != 150 || u1["outputTokens"].(float64) != 15 ||
		u1["cost"].(float64) != 2 || u1["currency"] != "CNY" {
		t.Fatalf("u1 分组 = %v", u1)
	}
	totals := byUser["totals"].(map[string]any)
	if totals["calls"].(float64) != 5 || totals["inputTokens"].(float64) != 1161 {
		t.Fatalf("totals = %v", totals)
	}
	costs := totals["costs"].([]any)
	if len(costs) != 1 || costs[0].(map[string]any)["currency"] != "CNY" || costs[0].(map[string]any)["cost"].(float64) != 5.2501 {
		t.Fatalf("totals.costs = %v", costs)
	}

	byDept := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "department"}))
	eqKeys(t, summaryKeys(t, byDept), f.other.String(), f.parent.String(), f.child.String(), "")

	byApp := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "app"}))
	eqKeys(t, summaryKeys(t, byApp), "", "crm", "oa")

	byPurpose := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "purpose"}))
	eqKeys(t, summaryKeys(t, byPurpose), "data", "personal", "build")

	byModel := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "model"}))
	eqKeys(t, summaryKeys(t, byModel), f.model)

	byDay := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "day"}))
	eqKeys(t, summaryKeys(t, byDay), "2026-12-14", "2026-12-15")
	byDayUTC := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "day", "timeZone": "UTC"}))
	eqKeys(t, summaryKeys(t, byDayUTC), "2026-12-14")

	// 截断：只返回前 1 组，totals 仍为全量
	limited := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "user", "limit": 1}))
	eqKeys(t, summaryKeys(t, limited), f.u3.String())
	if limited["truncated"] != true || limited["totals"].(map[string]any)["calls"].(float64) != 5 {
		t.Fatalf("截断输出 = %v", limited)
	}

	// 筛选：部门（不含/含下级）、应用、用途
	only := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "user", "departmentId": f.parent.String()}))
	eqKeys(t, summaryKeys(t, only), f.u1.String())
	tree := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "user", "departmentId": f.parent.String(), "includeChildren": true}))
	eqKeys(t, summaryKeys(t, tree), f.u1.String(), f.u2.String())
	crm := e.mustInvoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "user", "app": "crm"}))
	eqKeys(t, summaryKeys(t, crm), f.u1.String(), f.u2.String())
	if summaryItem(t, crm, f.u1.String())["cost"].(float64) != 1.5 {
		t.Fatalf("app=crm 时 u1 金额应为 1.5：%v", crm)
	}

	// 校验
	_, err := e.invoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "nope"}))
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, capID, map[string]any{"from": "2025-01-01T00:00:00Z", "to": "2026-12-16T00:00:00Z", "groupBy": "user"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, capID, f.args(map[string]any{"groupBy": "day", "timeZone": "Mars/Base"}))
	wantCode(t, err, contract.CodeValidationFailed)
}

func TestBillingUsageSummaryScope(t *testing.T) {
	f := newReportFixture(t)
	e := f.e
	const capID = "platform.billing.usage.summary"
	// 分级管理员（管辖 parent，含下级 child）：只见 u1、u2
	oa := e.mustInvoke(t, principal(f.orgAdmin), capID, f.args(map[string]any{"groupBy": "user"}))
	eqKeys(t, summaryKeys(t, oa), f.u1.String(), f.u2.String())
	if oa["totals"].(map[string]any)["calls"].(float64) != 3 {
		t.Fatalf("分级管理员 totals 应只含范围内 3 条：%v", oa)
	}
	tree := e.mustInvoke(t, principal(f.orgAdmin), capID, f.args(map[string]any{"groupBy": "user", "departmentId": f.parent.String(), "includeChildren": true}))
	eqKeys(t, summaryKeys(t, tree), f.u1.String(), f.u2.String())
	_, err := e.invoke(t, principal(f.orgAdmin), capID, f.args(map[string]any{"groupBy": "user", "departmentId": f.other.String()}))
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, principal(f.orgAdmin), capID, f.args(map[string]any{"groupBy": "user", "userId": f.u3.String()}))
	wantCode(t, err, contract.CodeForbidden)
	// 普通员工：只见本人
	me := e.mustInvoke(t, principal(f.u3), capID, f.args(map[string]any{"groupBy": "app"}))
	eqKeys(t, summaryKeys(t, me), "")
	if me["totals"].(map[string]any)["calls"].(float64) != 2 {
		t.Fatalf("员工 totals = %v", me)
	}
	_, err = e.invoke(t, principal(f.u3), capID, f.args(map[string]any{"groupBy": "user", "userId": f.u1.String()}))
	wantCode(t, err, contract.CodeForbidden)
}

func TestBillingUsageQueryAppAndChildren(t *testing.T) {
	f := newReportFixture(t)
	e := f.e
	n := func(out map[string]any) int { return len(out["items"].([]any)) }
	if got := n(e.mustInvoke(t, e.admin, "platform.billing.usage.query", f.args(map[string]any{"app": "crm"}))); got != 2 {
		t.Fatalf("app=crm 应 2 条，得到 %d", got)
	}
	if got := n(e.mustInvoke(t, e.admin, "platform.billing.usage.query", f.args(map[string]any{"departmentId": f.parent.String()}))); got != 2 {
		t.Fatalf("parent 不含下级应 2 条，得到 %d", got)
	}
	if got := n(e.mustInvoke(t, e.admin, "platform.billing.usage.query", f.args(map[string]any{"departmentId": f.parent.String(), "includeChildren": true}))); got != 3 {
		t.Fatalf("parent 含下级应 3 条，得到 %d", got)
	}
	if got := n(e.mustInvoke(t, principal(f.orgAdmin), "platform.billing.usage.query", f.args(map[string]any{"departmentId": f.parent.String(), "includeChildren": true, "app": "crm"}))); got != 2 {
		t.Fatalf("分级管理员 parent 含下级 + crm 应 2 条，得到 %d", got)
	}
	exp := e.mustInvoke(t, e.admin, "platform.billing.usage.export", f.args(map[string]any{"departmentId": f.parent.String(), "includeChildren": true, "app": "crm"}))
	if exp["rows"].(float64) != 2 {
		t.Fatalf("导出 parent 含下级 + crm 应 2 行：%v", exp["rows"])
	}
}

// usage.query 明细带 estimated（ADR-197：提供方未返回用量时按字节估算），界面标「估算」；未估算的记录不带该字段。
func TestBillingUsageQueryEstimated(t *testing.T) {
	f := newReportFixture(t)
	e := f.e
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.usage_record SET estimated = true WHERE model_id = $1 AND user_id = $2`, f.model, f.u2)
		return err
	})
	out := e.mustInvoke(t, e.admin, "platform.billing.usage.query", f.args(nil))
	est := 0
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		if v, ok := m["estimated"]; ok {
			if v != true || m["userId"] != f.u2.String() {
				t.Fatalf("只有估算记录带 estimated=true：%v", m)
			}
			est++
		}
	}
	if est != 1 {
		t.Fatalf("应有 1 条估算记录，得到 %d", est)
	}
}
