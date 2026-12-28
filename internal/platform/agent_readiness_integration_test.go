package platform

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 20.6.6 节 / ADR-209：platform.agent.readiness 就绪清单。

func readyItemOf(t *testing.T, out map[string]any, key string) map[string]any {
	t.Helper()
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		if m["key"] == key {
			return m
		}
	}
	t.Fatalf("就绪清单缺少 %s：%v", key, out)
	return nil
}

func wantReadiness(t *testing.T, out map[string]any, key, status string, blocking bool) map[string]any {
	t.Helper()
	it := readyItemOf(t, out, key)
	if it["status"] != status || it["blocking"] != blocking {
		t.Fatalf("%s = %v，期望 status=%s blocking=%v", key, it, status, blocking)
	}
	f, _ := it["facts"].(map[string]any)
	return f
}

func TestAgentReadiness(t *testing.T) {
	// 未来独占账期隔离共享测试库（其他测试的近 30 天用量不会落入窗口）；UTC 月末 20:00 在上海已是下月 1 日
	m := billingUniqueMonth()
	now := m.AddDate(0, 1, 0).Add(-4 * time.Hour)
	period := m.AddDate(0, 1, 0)
	sh, _ := time.LoadLocation("Asia/Shanghai")
	configured := false
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Location = sh
		d.AssistantState = func(context.Context) (AssistantState, error) {
			return AssistantState{Enabled: true, Configured: configured}, nil
		}
	})
	e.billingEnsureAuditPartitions(t, now)
	e.isolateSettings(t, SettingBillingEnforce, settingAssistantModel, settingAssistantSuspendedUsers, store.SettingDeploymentID)
	dep := uniq("ready-dep")
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())`, store.SettingDeploymentID, fmt.Sprintf("%q", dep))
	org := billingOrgIDForDeployment(dep)
	model := uniq("ready_model")
	const id = "platform.agent.readiness"

	// 非平台管理员：forbidden
	_, err := e.invoke(t, principal(e.seedUser(t, uniq("ready_u"))), id, map[string]any{})
	wantCode(t, err, contract.CodeForbidden)

	// 未配置模型：model 阻塞、ready=false；计费默认只计量
	out := e.mustInvoke(t, e.admin, id, map[string]any{})
	if out["ready"] != false || out["billingMode"] != "metering" {
		t.Fatalf("未配置模型时 = %v", out)
	}
	wantReadiness(t, out, "assistant_enabled", "ok", false)
	wantReadiness(t, out, "model", "todo", true)
	if f := wantReadiness(t, out, "billing", "info", false); f["enabled"] != false {
		t.Fatalf("billing facts = %v", f)
	}
	wantReadiness(t, out, "budget", "info", false)
	wantReadiness(t, out, "browser", "off", false)
	for _, k := range []string{"skills", "mcp", "suspended"} {
		wantReadiness(t, out, k, "info", false)
	}
	if st := readyItemOf(t, out, "runtime")["status"]; st != "ok" && st != "warn" && st != "off" {
		t.Fatalf("runtime status = %v", st)
	}

	// 配置模型但无价目：计费关 → warn，不阻塞；ready=true
	configured = true
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())`, settingAssistantModel, fmt.Sprintf("%q", model))
	out = e.mustInvoke(t, e.admin, id, map[string]any{})
	if f := wantReadiness(t, out, "model", "ok", false); f["model"] != model {
		t.Fatalf("model facts = %v", f)
	}
	f := wantReadiness(t, out, "price", "warn", false)
	if !slices.Contains(f["missingModels"].([]any), any(model)) {
		t.Fatalf("missingModels 应含 %s：%v", model, f)
	}
	if out["ready"] != true {
		t.Fatalf("只计量模式下缺价目不阻塞：%v", out)
	}

	// 开启计费：缺价目与无组织额度均阻塞
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	out = e.mustInvoke(t, e.admin, id, map[string]any{})
	if out["billingMode"] != "enforcing" || out["ready"] != false {
		t.Fatalf("计费开启 = %v", out)
	}
	wantReadiness(t, out, "price", "todo", true)
	wantReadiness(t, out, "budget", "todo", true)

	// 补价目与当期（上海时区的下月）组织预算 → 全部就绪
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2, "effectiveFrom": m.Format(time.RFC3339)})
	e.exec(t, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES (gen_random_uuid(), 'org', $1, $2, 100, 0, 0, now())`, org, period)
	out = e.mustInvoke(t, e.admin, id, map[string]any{})
	wantReadiness(t, out, "price", "ok", false)
	if f := wantReadiness(t, out, "budget", "ok", false); f["orgAvailable"].(float64) != 100 {
		t.Fatalf("budget facts = %v", f)
	}
	if out["ready"] != true {
		t.Fatalf("全部就绪 = %v", out)
	}

	// 近期用过但已不在配置里的旧模型：只在用量里出现，不算缺价目（ADR-485）
	oldModel := uniq("ready_old")
	e.exec(t, `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot)
VALUES ($1, $2, 'personal', $3, 'CNY', '{}'::jsonb)`, now.Add(-24*time.Hour), e.admin.UserID, oldModel)
	out = e.mustInvoke(t, e.admin, id, map[string]any{})
	if f := wantReadiness(t, out, "price", "ok", false); slices.Contains(f["missingModels"].([]any), any(oldModel)) {
		t.Fatalf("旧模型不应列为缺价目：%v", f)
	}

	// 个人助理总开关关闭：阻塞
	e.svc.SetAssistantEnabled(false)
	out = e.mustInvoke(t, e.admin, id, map[string]any{})
	wantReadiness(t, out, "assistant_enabled", "todo", true)
	e.svc.SetAssistantEnabled(true)
}

// ADR-213：暂停 / 恢复某员工的个人助理。
func TestAssistantSuspension(t *testing.T) {
	e, _, user := personalChatTestEnv(t)
	e.isolateSettings(t, settingAssistantSuspendedUsers)
	dept := e.seedBillingDept(t, uniq("susp_d"))
	other := e.seedBillingDept(t, uniq("susp_o"))
	e.billingAddUserDept(t, user, dept)
	outsider := e.seedUser(t, uniq("susp_x"))
	e.billingAddUserDept(t, outsider, other)
	orgAdmin := e.seedUser(t, uniq("susp_oa"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept)

	list := func(p *contract.Principal) []any {
		return e.mustInvoke(t, p, "platform.assistant.suspension.list", map[string]any{})["items"].([]any)
	}
	if n := len(list(e.admin)); n != 0 {
		t.Fatalf("初始暂停名单应为空：%d", n)
	}

	// 普通员工不能暂停他人
	_, err := e.invoke(t, principal(outsider), "platform.assistant.suspension.set", map[string]any{"userId": user.String(), "suspended": true})
	wantCode(t, err, contract.CodeForbidden)
	// 分级管理员：范围内可以，范围外不行
	_, err = e.invoke(t, principal(orgAdmin), "platform.assistant.suspension.set", map[string]any{"userId": outsider.String(), "suspended": true})
	wantCode(t, err, contract.CodeForbidden)
	out := e.mustInvoke(t, principal(orgAdmin), "platform.assistant.suspension.set", map[string]any{"userId": user.String(), "suspended": true, "note": "离职交接中"})
	if out["suspended"] != true || out["userId"] != user.String() {
		t.Fatalf("set = %v", out)
	}
	// 幂等：重复暂停不重复记录
	e.mustInvoke(t, e.admin, "platform.assistant.suspension.set", map[string]any{"userId": user.String(), "suspended": true})
	e.mustInvoke(t, e.admin, "platform.assistant.suspension.set", map[string]any{"userId": outsider.String(), "suspended": true})
	items := list(e.admin)
	if len(items) != 2 {
		t.Fatalf("平台管理员应看到 2 人：%v", items)
	}
	first := items[0].(map[string]any)
	if first["userId"] != user.String() || first["note"] != "离职交接中" || first["by"] != orgAdmin.String() || first["at"] == "" {
		t.Fatalf("暂停记录 = %v", first)
	}
	// 分级管理员只看到范围内
	if oa := list(principal(orgAdmin)); len(oa) != 1 || oa[0].(map[string]any)["userId"] != user.String() {
		t.Fatalf("分级管理员名单 = %v", oa)
	}
	// 普通员工不能读名单
	_, err = e.invoke(t, principal(outsider), "platform.assistant.suspension.list", map[string]any{})
	wantCode(t, err, contract.CodeForbidden)
	// 名单设置不能经 settings.update 直接改
	_, err = e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": settingAssistantSuspendedUsers, "value": []any{}})
	if err == nil {
		t.Fatal("assistant.suspended_users 应为只读设置")
	}

	// 被暂停者发起对话 → forbidden
	_, err = e.personalChat(t, principal(user), map[string]any{"message": "帮我查一下"})
	wantCode(t, err, contract.CodeForbidden)

	// 恢复后可以对话
	out = e.mustInvoke(t, e.admin, "platform.assistant.suspension.set", map[string]any{"userId": user.String(), "suspended": false})
	if out["suspended"] != false {
		t.Fatalf("恢复 = %v", out)
	}
	e.mustPersonalChat(t, principal(user), map[string]any{"message": "帮我查一下"})
	if n := len(list(e.admin)); n != 1 {
		t.Fatalf("恢复后名单应剩 1 人：%d", n)
	}
}

// 越权修复（ADR-523）：分级管理员不能解除自己的暂停，也不能暂停或恢复范围内的平台管理员、同级分级管理员。
func TestAssistantSuspensionManagedOnly(t *testing.T) {
	e, _, _ := personalChatTestEnv(t)
	e.isolateSettings(t, settingAssistantSuspendedUsers)
	dept := e.seedBillingDept(t, uniq("susp_m"))
	orgAdmin := e.seedUser(t, uniq("susp_ma"))
	e.billingAddUserDept(t, orgAdmin, dept)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, orgAdmin, dept)
	padmin := e.seedUser(t, uniq("susp_mp"))
	e.billingAddUserDept(t, padmin, dept)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, padmin)
	peer := e.seedUser(t, uniq("susp_mq"))
	e.billingAddUserDept(t, peer, dept)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, peer, dept)

	e.mustInvoke(t, e.admin, "platform.assistant.suspension.set", map[string]any{"userId": orgAdmin.String(), "suspended": true})
	_, err := e.invoke(t, principal(orgAdmin), "platform.assistant.suspension.set", map[string]any{"userId": orgAdmin.String(), "suspended": false})
	wantCode(t, err, contract.CodeForbidden)
	for _, target := range []uuid.UUID{padmin, peer} {
		_, err = e.invoke(t, principal(orgAdmin), "platform.assistant.suspension.set", map[string]any{"userId": target.String(), "suspended": true})
		wantCode(t, err, contract.CodeForbidden)
	}
}

// unavailableBrowser 模拟桥初始化失败（如站点地址不是 https）：实现可选的 BrowserAvailability（ADR-550）。
type unavailableBrowser struct{ *fakeBrowserBridge }

func (unavailableBrowser) BrowserUnavailable() string { return "站点地址不是 https" }

// 浏览器插件桥不可用时，就绪清单显示 "需要注意" 并带原因，不再显示 "已就绪"（ADR-550）。
func TestAgentReadinessBrowserUnavailable(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) { d.Browser = unavailableBrowser{newFakeBrowserBridge()} })
	out := e.mustInvoke(t, e.admin, "platform.agent.readiness", map[string]any{})
	if f := wantReadiness(t, out, "browser", "warn", false); f["reason"] != "站点地址不是 https" {
		t.Fatalf("browser facts = %v", f)
	}
}

// 浏览器插件管理页的概况也按桥的实际状态给出 available 与原因（ADR-550）。
func TestBrowserAdminOverviewUnavailable(t *testing.T) {
	e, _ := newBrowserDeviceEnv(t, func(d *Deps) { d.Browser = unavailableBrowser{newFakeBrowserBridge()} })
	ov := e.mustBrowserInvoke(t, e.admin, "platform.browser.admin.overview", map[string]any{})
	if ov["available"] != false || ov["reason"] != "站点地址不是 https" {
		t.Fatalf("admin.overview = %v", ov)
	}
}
