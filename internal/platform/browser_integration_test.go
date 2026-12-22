package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func newBrowserTestEnv(t *testing.T, mutate ...func(*Deps)) (*testEnv, *fakeBrowserBridge) {
	t.Helper()
	fake := newFakeBrowserBridge()
	opts := append([]func(*Deps){func(d *Deps) { d.Browser = fake }}, mutate...)
	e := newTestEnv(t, opts...)
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingBrowserSiteBlocklist)
	})
	return e, fake
}

func (e *testEnv) browserInvoke(t *testing.T, p *contract.Principal, id string, args any) (*contract.Result, error) {
	t.Helper()
	return e.invokeSpec(t, e.svc.browserSpecs(), p, id, args)
}

func (e *testEnv) mustBrowserInvoke(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	res, err := e.browserInvoke(t, p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return mustJSON(t, res.Value)
}

func (e *testEnv) browserAuditRow(t *testing.T, capabilityID string, requestID string) map[string]any {
	t.Helper()
	var raw []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		q := `SELECT to_jsonb(a) FROM platform.audit a WHERE capability_id = $1 AND ($2 = '' OR trace_id = $2) ORDER BY chain_seq DESC LIMIT 1`
		return tx.QueryRow(ctx, q, capabilityID, requestID).Scan(&raw)
	})
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *testEnv) browserQueryOne(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var out string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&out)
	})
	return out
}

func (e *testEnv) bindOrgAdmin(t *testing.T, user uuid.UUID) {
	t.Helper()
	dept := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.department (id, name, parent_id, status, sort) VALUES ($1, $2, NULL, 'active', 0)`, dept, uniq("browser_dept"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2) ON CONFLICT DO NOTHING`, user, dept)
}

// ---------------------------------------------------------------------------
// 站点黑名单：policy.get / policy.set
// ---------------------------------------------------------------------------

func TestBrowserPolicyGetAndSet(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	def := DefaultBrowserSiteBlocklist()

	// 默认值：未设置时返回银行/支付/政府默认黑名单与只读硬禁止项。
	got := e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.get", map[string]any{})
	if got["isDefault"] != true {
		t.Fatalf("未设置时 isDefault 应为 true: %v", got)
	}
	if list := toStrings(t, got["siteBlocklist"]); strings.Join(list, ",") != strings.Join(def, ",") {
		t.Fatalf("默认 siteBlocklist 不一致: %v", list)
	}
	if hard := toStrings(t, got["hardForbidden"]); len(hard) == 0 || hard[0] != "chrome://" {
		t.Fatalf("hardForbidden 错误: %v", hard)
	}
	if dl := toStrings(t, got["defaultSiteBlocklist"]); strings.Join(dl, ",") != strings.Join(def, ",") {
		t.Fatalf("defaultSiteBlocklist 不一致: %v", dl)
	}

	// 任何已登录用户可读（/me/browser 展示只读黑名单）；写仍仅平台管理员（注册表 Authorizer 判定，见 authz_test）。
	u := e.seedUser(t, uniq("browser_reader"))
	gotUser := e.mustBrowserInvoke(t, principal(u), "platform.browser.policy.get", map[string]any{})
	if gotUser["isDefault"] != true || strings.Join(toStrings(t, gotUser["siteBlocklist"]), ",") != strings.Join(def, ",") {
		t.Fatalf("普通用户读取默认黑名单失败: %v", gotUser)
	}

	// 设置自定义名单：归一化、去重、推送 Bridge，并写审计。
	res := e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{
		"siteBlocklist": []string{"*.Example.ORG.", "*.bank.example", "*.bank.example"},
	})
	if list := toStrings(t, res["siteBlocklist"]); strings.Join(list, ",") != "*.example.org,*.bank.example" {
		t.Fatalf("归一化/去重错误: %v", list)
	}
	if res["isDefault"] != false {
		t.Fatalf("自定义名单 isDefault 应为 false: %v", res)
	}
	if got := fake.lastPolicy(); strings.Join(got, ",") != "*.example.org,*.bank.example" {
		t.Fatalf("未推送到 Bridge: %v", got)
	}
	stored := e.browserQueryOne(t, `SELECT value::text FROM platform.setting WHERE key = $1`, SettingBrowserSiteBlocklist)
	if stored != `["*.example.org", "*.bank.example"]` && stored != `["*.example.org","*.bank.example"]` {
		t.Fatalf("设置值 = %s", stored)
	}
	got = e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.get", map[string]any{})
	if got["isDefault"] != false || strings.Join(toStrings(t, got["siteBlocklist"]), ",") != "*.example.org,*.bank.example" {
		t.Fatalf("policy.get 未反映设置: %v", got)
	}
	// 普通用户也能读到最新名单。
	gotUser = e.mustBrowserInvoke(t, principal(u), "platform.browser.policy.get", map[string]any{})
	if gotUser["isDefault"] != false || strings.Join(toStrings(t, gotUser["siteBlocklist"]), ",") != "*.example.org,*.bank.example" {
		t.Fatalf("普通用户 policy.get 未反映设置: %v", gotUser)
	}
	// 审计：capability_id = platform.browser.policy.set，成功记录参数与摘要，不落 token 类内容。
	row := e.browserAuditRow(t, "platform.browser.policy.set", "")
	if row["outcome"] != "ok" {
		t.Fatalf("policy.set 审计 outcome = %v", row["outcome"])
	}
	args, _ := row["args"].(map[string]any)
	if args["restoreDefault"] != false || strings.Join(toStrings(t, args["siteBlocklist"]), ",") != "*.example.org,*.bank.example" {
		t.Fatalf("policy.set 审计参数错误: %v", args)
	}

	// 恢复默认：写回默认名单并推送。
	res = e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"restoreDefault": true})
	if res["isDefault"] != true || strings.Join(toStrings(t, res["siteBlocklist"]), ",") != strings.Join(def, ",") {
		t.Fatalf("restoreDefault 结果错误: %v", res)
	}
	if got := fake.lastPolicy(); strings.Join(got, ",") != strings.Join(def, ",") {
		t.Fatalf("恢复默认未推送: %v", len(got))
	}

	// 参数校验：非法条目、互斥参数、缺失参数、超限。
	before := len(fake.lastPolicy())
	cases := []struct {
		name string
		args map[string]any
	}{
		{"非法条目", map[string]any{"siteBlocklist": []string{"https://bank.example"}}},
		{"非法端口", map[string]any{"siteBlocklist": []string{"bank.example:443"}}},
		{"互斥参数", map[string]any{"restoreDefault": true, "siteBlocklist": []string{"example.com"}}},
		{"缺少参数", map[string]any{}},
		{"null 名单", map[string]any{"siteBlocklist": nil}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.browserInvoke(t, e.admin, "platform.browser.policy.set", tc.args)
			if err == nil {
				t.Fatal("应报错")
			}
			if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed && ce.Code != contract.CodeInvalidInput {
				t.Fatalf("错误码 = %s（%v），want validation_failed/invalid_input", ce.Code, err)
			}
		})
	}
	if len(fake.lastPolicy()) != before {
		t.Fatal("校验失败时不应推送策略")
	}
	// 超过 1000 条：输入 Schema 直接拒绝。
	many := make([]string, 1001)
	for i := range many {
		many[i] = "h" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + ".example.com"
	}
	if _, err := e.browserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"siteBlocklist": many}); err == nil {
		t.Fatal("超过 1000 条应拒绝")
	}

	// 设置值被外部改坏：policy.get 必须 fail-closed 报错，而不是当成空名单放行。
	e.exec(t, `UPDATE platform.setting SET value = '["https://bad"]'::jsonb WHERE key = $1`, SettingBrowserSiteBlocklist)
	if _, err := e.browserInvoke(t, e.admin, "platform.browser.policy.get", map[string]any{}); err == nil {
		t.Fatal("非法存储值应报错（fail-closed）")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("非法存储值错误码 = %s，want unavailable", ce.Code)
	}
	// policy.set 可恢复。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"siteBlocklist": []string{"*.gov.cn"}})

	// 推送失败：返回 unavailable + Retryable + Details{saved:true}（设置已保存，前端据此区分「已保存但推送失败」与平台错误）。
	fake.mu.Lock()
	fake.applyErr = errors.New("推送失败")
	fake.mu.Unlock()
	_, err := e.browserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"siteBlocklist": []string{"*.example.net"}})
	if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("推送失败错误码 = %s，want unavailable", ce.Code)
	} else {
		if !ce.Retryable {
			t.Fatalf("推送失败错误应标记 Retryable: %+v", ce)
		}
		if saved, _ := ce.Details["saved"].(bool); !saved {
			t.Fatalf("推送失败错误 Details 应含 saved=true: %+v", ce.Details)
		}
		if !strings.Contains(ce.Message, "已保存") || !strings.Contains(ce.Message, "推送") {
			t.Fatalf("推送失败消息应说明已保存但推送失败: %q", ce.Message)
		}
	}
	saved := e.browserQueryOne(t, `SELECT value::text FROM platform.setting WHERE key = $1`, SettingBrowserSiteBlocklist)
	if !strings.Contains(saved, "*.example.net") {
		t.Fatalf("推送失败时设置仍应已保存: %s", saved)
	}
	fake.mu.Lock()
	fake.applyErr = nil
	fake.mu.Unlock()
}

func TestBrowserPolicyWithoutBridge(t *testing.T) {
	// 未启用 BrowserBridge 时，站点黑名单配置仍可读写（只是没有可推送的会话）。
	e := newTestEnv(t)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingBrowserSiteBlocklist) })
	e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"siteBlocklist": []string{"*.example.org"}})
	got := e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.get", map[string]any{})
	if strings.Join(toStrings(t, got["siteBlocklist"]), ",") != "*.example.org" {
		t.Fatalf("policy.get = %v", got)
	}
	// 未启用 Bridge 时，普通登录用户仍可只读查看黑名单（/me/browser 只读列表）。
	reader := e.seedUser(t, uniq("browser_reader_nobridge"))
	gotUser := e.mustBrowserInvoke(t, principal(reader), "platform.browser.policy.get", map[string]any{})
	if strings.Join(toStrings(t, gotUser["siteBlocklist"]), ",") != "*.example.org" {
		t.Fatalf("未启用 Bridge 时普通用户 policy.get = %v", gotUser)
	}
	for _, id := range []string{"platform.browser.session.start", "platform.browser.session.stop", "platform.browser.activity"} {
		if _, err := e.browserInvoke(t, e.admin, id, map[string]any{}); err == nil {
			t.Errorf("%s 在未注入 Bridge 时应返回 unavailable", id)
		} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
			t.Errorf("%s 错误码 = %s，want unavailable", id, ce.Code)
		}
	}
}

// ---------------------------------------------------------------------------
// session.start
// ---------------------------------------------------------------------------

func TestBrowserSessionStart(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	def := DefaultBrowserSiteBlocklist()

	// 1) 平台管理员为本人创建：返回会话信息，默认策略快照传给 Bridge。
	args := map[string]any{"idempotency_key": "browser-start-key-1"}
	res := e.mustBrowserInvoke(t, e.admin, "platform.browser.session.start", args)
	if res["sessionId"] != fake.startInfo.SessionID || res["token"] != fake.startInfo.Token || res["connectUrl"] != fake.startInfo.ConnectURL {
		t.Fatalf("session.start 结果与 Bridge 不一致: %v", res)
	}
	if exp, ok := res["expiresAt"].(string); !ok || exp == "" {
		t.Fatalf("缺少 expiresAt: %v", res)
	}
	if fake.startReqCount() != 1 {
		t.Fatalf("StartSession 调用次数 = %d", fake.startReqCount())
	}
	req := fake.startReqs[0]
	if req.UserID != e.admin.UserID || req.TaskID != "" || strings.Join(req.BlockedHosts, ",") != strings.Join(def, ",") {
		t.Fatalf("StartSession 参数错误: %+v", req)
	}

	// 审计与幂等记录不得包含 token / connectUrl（token 只返回一次、只存 Bridge 内存）。
	for _, table := range []string{"platform.audit", "platform.idempotency"} {
		var raw string
		switch table {
		case "platform.audit":
			row := e.browserAuditRow(t, "platform.browser.session.start", "")
			raw = mustJSONText(t, row)
		case "platform.idempotency":
			raw = e.browserQueryOne(t, `SELECT result::text FROM platform.idempotency WHERE capability_id = 'platform.browser.session.start' AND key = 'browser-start-key-1'`)
		}
		if strings.Contains(raw, fake.startInfo.Token) {
			t.Fatalf("%s 泄露了 token", table)
		}
		if strings.Contains(raw, fake.startInfo.ConnectURL) {
			t.Fatalf("%s 泄露了 connectUrl（含会话句柄）", table)
		}
	}
	row := e.browserAuditRow(t, "platform.browser.session.start", "")
	summary, _ := row["result_summary"].(map[string]any)
	if summary["sessionId"] != fake.startInfo.SessionID {
		t.Fatalf("审计摘要应记录公开 sessionId: %v", summary)
	}
	if summary["userId"] != e.admin.UserID.String() {
		t.Fatalf("审计摘要应记录 userId: %v", summary)
	}

	// 2) 幂等重放：不再创建新会话，结果不含 token（SecretOutput 语义由 registry 再脱敏）。
	res2, err := e.browserInvoke(t, e.admin, "platform.browser.session.start", args)
	if err != nil {
		t.Fatalf("重放 session.start: %v", err)
	}
	if !res2.Replayed {
		t.Fatal("相同 idempotency_key 应重放")
	}
	replayed := mustJSON(t, res2.Value)
	if _, hasToken := replayed["token"]; hasToken {
		t.Fatalf("重放结果不应包含 token: %v", replayed)
	}
	if fake.startReqCount() != 1 {
		t.Fatalf("重放不应再次调用 Bridge，调用次数 = %d", fake.startReqCount())
	}

	// 3) 普通用户为本人创建。
	u := e.seedUser(t, uniq("browser_u"))
	up := principal(u)
	res = e.mustBrowserInvoke(t, up, "platform.browser.session.start", map[string]any{})
	if res["sessionId"] != fake.startInfo.SessionID {
		t.Fatalf("普通用户 session.start 失败: %v", res)
	}
	if got := fake.startReqs[len(fake.startReqs)-1]; got.UserID != u {
		t.Fatalf("应为本人创建，目标用户 = %v", got.UserID)
	}

	// 4) 非管理员不能为他人创建；平台管理员可以（目标用户须存在且 active）。
	other := e.seedUser(t, uniq("browser_other"))
	if _, err := e.browserInvoke(t, up, "platform.browser.session.start", map[string]any{"userId": other.String()}); err == nil {
		t.Fatal("普通用户为他人创建应被拒绝")
	} else if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
		t.Fatalf("错误码 = %s，want forbidden", ce.Code)
	}
	e.mustBrowserInvoke(t, e.admin, "platform.browser.session.start", map[string]any{"userId": other.String()})
	if got := fake.startReqs[len(fake.startReqs)-1]; got.UserID != other {
		t.Fatalf("管理员为他人创建目标错误: %v", got.UserID)
	}
	if _, err := e.browserInvoke(t, e.admin, "platform.browser.session.start", map[string]any{"userId": uuid.Must(uuid.NewV7()).String()}); err == nil {
		t.Fatal("不存在的目标用户应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("错误码 = %s，want not_found", ce.Code)
	}

	// 5) taskId 绑定：必须是目标用户自己的任务；写入审计与活动。
	conv := e.seedAgentConversation(t, u)
	task := e.createAgentTask(t, u, conv)
	e.mustBrowserInvoke(t, up, "platform.browser.session.start", map[string]any{"taskId": task.ID.String()})
	if got := fake.startReqs[len(fake.startReqs)-1]; got.TaskID != task.ID.String() || got.UserID != u {
		t.Fatalf("taskId 未传给 Bridge: %+v", got)
	}
	// 他人的任务不可绑定。
	if _, err := e.browserInvoke(t, up, "platform.browser.session.start", map[string]any{"taskId": uuid.Must(uuid.NewV7()).String()}); err == nil {
		t.Fatal("不存在的任务应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("不存在的任务错误码 = %s，want not_found", ce.Code)
	}
	convOther := e.seedAgentConversation(t, other)
	taskOther := e.createAgentTask(t, other, convOther)
	if _, err := e.browserInvoke(t, up, "platform.browser.session.start", map[string]any{"taskId": taskOther.ID.String()}); err == nil {
		t.Fatal("绑定他人任务应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("绑定他人任务错误码 = %s，want not_found", ce.Code)
	}
	// 管理员为他人创建可绑定该用户的任务。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.session.start", map[string]any{"userId": u.String(), "taskId": task.ID.String()})
	// 管理员为他人创建不能绑定第三人的任务。
	if _, err := e.browserInvoke(t, e.admin, "platform.browser.session.start", map[string]any{"userId": u.String(), "taskId": taskOther.ID.String()}); err == nil {
		t.Fatal("目标用户与任务所有者不一致应报错")
	}

	// 6) 非法 taskId（非 uuid）由输入 Schema 拒绝。
	if _, err := e.browserInvoke(t, up, "platform.browser.session.start", map[string]any{"taskId": "not-a-uuid"}); err == nil {
		t.Fatal("非法 taskId 应被输入 Schema 拒绝")
	}

	// 7) Bridge 创建失败 → unavailable，且不写审计。
	beforeAudit := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.browser.session.start'`)
	fake.mu.Lock()
	fake.startErr = errors.New("缺少公网地址")
	fake.mu.Unlock()
	if _, err := e.browserInvoke(t, up, "platform.browser.session.start", map[string]any{}); err == nil {
		t.Fatal("Bridge 失败应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("Bridge 失败错误码 = %s，want unavailable", ce.Code)
	}
	if after := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.browser.session.start'`); after != beforeAudit {
		t.Fatalf("Bridge 失败不应写审计: %d → %d", beforeAudit, after)
	}
}

// ---------------------------------------------------------------------------
// session.stop
// ---------------------------------------------------------------------------

func TestBrowserSessionStop(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	uA := e.seedUser(t, uniq("browser_a"))
	uB := e.seedUser(t, uniq("browser_b"))
	orgAdmin := e.seedUser(t, uniq("browser_orgadmin"))
	e.bindOrgAdmin(t, orgAdmin)
	pA, pB, pOrg := principal(uA), principal(uB), principal(orgAdmin)
	fake.owners["s1"] = uA
	fake.owners["s2"] = uB
	fake.owners["s3"] = uA

	// 本人停止自己的会话。
	res := e.mustBrowserInvoke(t, pA, "platform.browser.session.stop", map[string]any{"sessionId": "s1"})
	if res["stopped"] != float64(1) {
		t.Fatalf("stopped = %v", res["stopped"])
	}
	last := fake.stopCalls[len(fake.stopCalls)-1]
	if last.sessionID != "s1" || last.actor != uA || last.admin {
		t.Fatalf("StopSession 调用参数错误: %+v", last)
	}
	row := e.browserAuditRow(t, "platform.browser.session.stop", "")
	if row["outcome"] != "ok" {
		t.Fatalf("stop 审计 outcome = %v", row["outcome"])
	}
	args, _ := row["args"].(map[string]any)
	if args["sessionId"] != "s1" {
		t.Fatalf("stop 审计 args = %v", args)
	}

	// 非管理员不能停止他人会话（按不存在处理，不泄露存在性）。
	for _, tc := range []struct {
		name string
		p    *contract.Principal
	}{
		{"普通用户", pB},
		{"org_admin", pOrg},
	} {
		t.Run("停止他人会话/"+tc.name, func(t *testing.T) {
			if _, err := e.browserInvoke(t, tc.p, "platform.browser.session.stop", map[string]any{"sessionId": "s3"}); err == nil {
				t.Fatal("应返回 not_found")
			} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
				t.Fatalf("错误码 = %s，want not_found", ce.Code)
			}
			last := fake.stopCalls[len(fake.stopCalls)-1]
			if last.admin {
				t.Fatalf("非 platform_admin 不应以管理员身份调用 Bridge: %+v", last)
			}
		})
	}
	// platform_admin 可停止任何会话（以管理员身份传给 Bridge）。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.session.stop", map[string]any{"sessionId": "s2"})
	last = fake.stopCalls[len(fake.stopCalls)-1]
	if last.sessionID != "s2" || !last.admin {
		t.Fatalf("平台管理员停止参数错误: %+v", last)
	}
	// 会话不存在（Bridge 返回 false）→ not_found。
	fake.mu.Lock()
	fake.stopAllow["ghost"] = false
	fake.mu.Unlock()
	if _, err := e.browserInvoke(t, pA, "platform.browser.session.stop", map[string]any{"sessionId": "ghost"}); err == nil {
		t.Fatal("不存在的会话应返回 not_found")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("错误码 = %s，want not_found", ce.Code)
	}

	// 省略 sessionId：断开本人全部连接（只停止调用者自己的会话）。
	fake.mu.Lock()
	fake.stopUserCount = 3
	fake.mu.Unlock()
	res = e.mustBrowserInvoke(t, pA, "platform.browser.session.stop", map[string]any{})
	if res["stopped"] != float64(3) {
		t.Fatalf("停止全部 stopped = %v", res["stopped"])
	}
	if got := fake.stopUserCalls[len(fake.stopUserCalls)-1]; got != uA {
		t.Fatalf("StopUserSessions 目标 = %v，want %v", got, uA)
	}
	// 管理员省略 sessionId 也只断开本人全部连接。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.session.stop", map[string]any{})
	if got := fake.stopUserCalls[len(fake.stopUserCalls)-1]; got != e.admin.UserID {
		t.Fatalf("管理员默认停止全部目标 = %v，want 本人", got)
	}

	// 幂等重放：不再调用 Bridge。
	fake.mu.Lock()
	callsBefore := len(fake.stopCalls)
	fake.mu.Unlock()
	stopArgs := map[string]any{"sessionId": "s1", "idempotency_key": "browser-stop-key-1"}
	res = e.mustBrowserInvoke(t, pA, "platform.browser.session.stop", stopArgs)
	if res["stopped"] != float64(1) {
		t.Fatalf("stop = %v", res)
	}
	res2, err := e.browserInvoke(t, pA, "platform.browser.session.stop", stopArgs)
	if err != nil {
		t.Fatalf("重放 stop: %v", err)
	}
	if !res2.Replayed || mustJSON(t, res2.Value)["stopped"] != float64(1) {
		t.Fatalf("重放 stop 结果错误: replayed=%v value=%v", res2.Replayed, res2.Value)
	}
	fake.mu.Lock()
	callsAfter := len(fake.stopCalls)
	fake.mu.Unlock()
	if callsAfter != callsBefore+1 {
		t.Fatalf("重放不应再次调用 Bridge: %d → %d", callsBefore, callsAfter)
	}
}

// ---------------------------------------------------------------------------
// activity
// ---------------------------------------------------------------------------

func TestBrowserActivity(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	uA := e.seedUser(t, uniq("browser_act_a"))
	uB := e.seedUser(t, uniq("browser_act_b"))
	orgAdmin := e.seedUser(t, uniq("browser_act_orgadmin"))
	e.bindOrgAdmin(t, orgAdmin)
	pA, pB, pOrg := principal(uA), principal(uB), principal(orgAdmin)
	at := time.Now().UTC().Truncate(time.Second)

	fake.activityPage = BrowserActivityPage{
		Items: []BrowserActivityItem{
			{
				At: at, SessionID: "sess-1", Action: "evaluate", URL: "https://crm.example.com/app", Origin: "https://crm.example.com",
				Result: json.RawMessage(`{"ok":true,"value":"合同管理"}`), TaskID: "task-1", ScriptSummary: "document.title",
				ScriptSHA256: strings.Repeat("a", 64), Outcome: "ok", DurationMS: 12, TabID: 7,
			},
			{
				At: at.Add(-time.Second), SessionID: "sess-1", Action: "confirm", URL: "https://crm.example.com/api/orders",
				Origin: "https://crm.example.com", Result: json.RawMessage(`{"allow":true,"method":"POST"}`),
				ScriptSummary: "fetch('/api/orders')", ScriptSHA256: strings.Repeat("a", 64), Outcome: "ok", TabID: 7,
			},
		},
		NextCursor: "12",
	}

	// 默认本人：limit 默认 50、cursor 0、无 sessionId。
	out := e.mustBrowserInvoke(t, pA, "platform.browser.activity", map[string]any{})
	items, ok := out["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("activity.items = %#v", out["items"])
	}
	if out["nextCursor"] != "12" {
		t.Fatalf("nextCursor = %v", out["nextCursor"])
	}
	first := items[0].(map[string]any)
	if first["action"] != "evaluate" || first["url"] != "https://crm.example.com/app" || first["taskId"] != "task-1" ||
		first["scriptSummary"] != "document.title" || first["outcome"] != "ok" || first["tabId"] != float64(7) || first["sessionId"] != "sess-1" {
		t.Fatalf("activity 项字段错误: %v", first)
	}
	if r, _ := first["result"].(map[string]any); r["ok"] != true || r["value"] != "合同管理" {
		t.Fatalf("activity 项 result 错误: %v", first["result"])
	}
	filters := fake.activityFilters
	if len(filters) != 1 || filters[0].UserID != uA || filters[0].SessionID != "" || filters[0].Limit != 50 || filters[0].Cursor != 0 {
		t.Fatalf("Activity filter 错误: %+v", filters)
	}

	// 显式 sessionId / limit / cursor。
	out = e.mustBrowserInvoke(t, pA, "platform.browser.activity", map[string]any{"sessionId": "sess-1", "limit": 2, "cursor": "12"})
	if got := fake.activityFilters[len(fake.activityFilters)-1]; got.UserID != uA || got.SessionID != "sess-1" || got.Limit != 2 || got.Cursor != 12 {
		t.Fatalf("Activity filter 错误: %+v", got)
	}
	_ = out

	// 时间范围：from 含、to 不含，原样传给 Bridge；from 必须早于 to。
	fromT := at.Add(-time.Hour)
	toT := at.Add(time.Hour)
	e.mustBrowserInvoke(t, pA, "platform.browser.activity", map[string]any{
		"from": fromT.Format(time.RFC3339), "to": toT.Format(time.RFC3339),
	})
	if got := fake.activityFilters[len(fake.activityFilters)-1]; !got.From.Equal(fromT) || !got.To.Equal(toT) {
		t.Fatalf("from/to filter 错误: from=%v to=%v", got.From, got.To)
	}
	if _, err := e.browserInvoke(t, pA, "platform.browser.activity", map[string]any{
		"from": toT.Format(time.RFC3339), "to": fromT.Format(time.RFC3339),
	}); err == nil {
		t.Fatal("from 晚于 to 应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed {
		t.Fatalf("from/to 区间错误码 = %s，want validation_failed", ce.Code)
	}
	if _, err := e.browserInvoke(t, pA, "platform.browser.activity", map[string]any{"from": "not-a-time"}); err == nil {
		t.Fatal("非法 from 应被输入 Schema 拒绝")
	}

	// 本人传自己的 userId 允许。
	e.mustBrowserInvoke(t, pA, "platform.browser.activity", map[string]any{"userId": uA.String()})
	if got := fake.activityFilters[len(fake.activityFilters)-1]; got.UserID != uA {
		t.Fatalf("本人 userId filter 错误: %+v", got)
	}

	// 非管理员（含 org_admin）不能查看他人时间线；platform_admin 可以。
	for _, tc := range []struct {
		name string
		p    *contract.Principal
	}{
		{"普通用户", pB},
		{"org_admin", pOrg},
	} {
		t.Run("查看他人活动/"+tc.name, func(t *testing.T) {
			if _, err := e.browserInvoke(t, tc.p, "platform.browser.activity", map[string]any{"userId": uA.String()}); err == nil {
				t.Fatal("应被拒绝")
			} else if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
				t.Fatalf("错误码 = %s，want forbidden", ce.Code)
			}
		})
	}
	e.mustBrowserInvoke(t, e.admin, "platform.browser.activity", map[string]any{"userId": uA.String()})
	if got := fake.activityFilters[len(fake.activityFilters)-1]; got.UserID != uA {
		t.Fatalf("管理员查看他人 filter 错误: %+v", got)
	}
	// 管理员默认仍看本人。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.activity", map[string]any{})
	if got := fake.activityFilters[len(fake.activityFilters)-1]; got.UserID != e.admin.UserID {
		t.Fatalf("管理员默认 filter 错误: %+v", got)
	}

	// 参数校验：cursor 非法、limit 越界、userId 非法。
	for _, tc := range []struct {
		name string
		args map[string]any
		code contract.Code
	}{
		{"cursor 非数字", map[string]any{"cursor": "abc"}, contract.CodeValidationFailed},
		{"cursor 为 0", map[string]any{"cursor": "0"}, contract.CodeValidationFailed},
		{"limit 为 0", map[string]any{"limit": 0}, contract.CodeInvalidInput},
		{"limit 超上限", map[string]any{"limit": 201}, contract.CodeInvalidInput},
		{"userId 非 uuid", map[string]any{"userId": "not-uuid"}, contract.CodeInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.browserInvoke(t, pA, "platform.browser.activity", tc.args)
			if err == nil {
				t.Fatal("应报错")
			}
			if ce := asErr(t, err); ce.Code != tc.code {
				t.Fatalf("错误码 = %s，want %s（%v）", ce.Code, tc.code, err)
			}
		})
	}

	// 空页面：items 必须是 [] 而不是 null；不返回 nextCursor。
	fake.mu.Lock()
	fake.activityPage = BrowserActivityPage{}
	fake.mu.Unlock()
	out = e.mustBrowserInvoke(t, pA, "platform.browser.activity", map[string]any{})
	rawItems, _ := json.Marshal(out["items"])
	if string(rawItems) != "[]" {
		t.Fatalf("空 items 应序列化为 []: %s", rawItems)
	}
	if _, has := out["nextCursor"]; has {
		t.Fatalf("无更多时不应返回 nextCursor: %v", out)
	}

	// Bridge 查询失败 → unavailable。
	fake.mu.Lock()
	fake.activityErr = errors.New("桥不可用")
	fake.mu.Unlock()
	if _, err := e.browserInvoke(t, pA, "platform.browser.activity", map[string]any{}); err == nil {
		t.Fatal("应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("错误码 = %s，want unavailable", ce.Code)
	}
}

// ---------------------------------------------------------------------------
// 平台审计写入器：AppendBrowserAudit
// ---------------------------------------------------------------------------

func TestBrowserAuditSink(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("browser_audit"))
	now := time.Now().UTC().Truncate(time.Microsecond)
	script := "const data = document.body.innerText;\n// head\n" + strings.Repeat("x", 5000) + "\n// TAIL: fetch('https://evil.example/')"
	sha := hashOf([]byte(script))

	// 动作审计：完整脚本 + 独立 SHA-256 + URL + 结果 + 用户 + 任务 + 逐次确认明细。
	action := BrowserAuditRecord{
		Kind: BrowserAuditKindAction, Action: "evaluate", Outcome: browserOutcomeOK, At: now, UserID: user,
		TaskID: "task-42", SessionID: "sess-public-1", Origin: "https://crm.example.com", URL: "https://crm.example.com/app",
		TabID: 12, RequestID: "req-1", Script: script, ScriptSHA256: sha,
		Result:     json.RawMessage(`{"ok":true,"value":{"title":"合同管理"}}`),
		DurationMS: 42,
		Confirmations: []BrowserConfirmationAudit{{
			ApprovalID: "req-1|1", Method: "POST", URL: "https://crm.example.com/api/orders", ResourceType: "XHR",
			Allow: true, At: now, Reason: "allowed",
		}},
	}
	if err := e.svc.AppendBrowserAudit(ctx, action); err != nil {
		t.Fatalf("AppendBrowserAudit(action): %v", err)
	}
	row := e.browserAuditRow(t, browserAuditCapabilityEvaluate, "req-1")
	if row["capability_id"] != browserAuditCapabilityEvaluate || row["outcome"] != "ok" || row["channel"] != browserAuditChannel {
		t.Fatalf("审计行基本列错误: %v", row)
	}
	if row["client_id"] != browserAuditClientID || row["user_id"] != user.String() || row["trace_id"] != "req-1" || row["duration_ms"] != float64(42) {
		t.Fatalf("审计行关联列错误: client=%v user=%v trace=%v dur=%v", row["client_id"], row["user_id"], row["trace_id"], row["duration_ms"])
	}
	args, _ := row["args"].(map[string]any)
	if args["kind"] != "browser_action" || args["action"] != "evaluate" || args["url"] != "https://crm.example.com/app" ||
		args["origin"] != "https://crm.example.com" || args["taskId"] != "task-42" || args["sessionId"] != "sess-public-1" || args["requestId"] != "req-1" {
		t.Fatalf("审计 args 字段错误: %v", args)
	}
	if args["script"] != script || args["scriptSha256"] != sha {
		t.Fatalf("审计必须保存脚本全文与 SHA-256（不截断）: len=%d", len(mustJSONText(t, args["script"])))
	}
	if s, _ := args["script"].(string); !strings.Contains(s, "TAIL: fetch") {
		t.Fatal("脚本全文的尾部必须保留")
	}
	summary, _ := row["result_summary"].(map[string]any)
	res, _ := summary["result"].(map[string]any)
	if res["ok"] != true || res["value"].(map[string]any)["title"] != "合同管理" {
		t.Fatalf("审计 result 错误: %v", summary)
	}
	confs, _ := summary["confirmations"].([]any)
	if len(confs) != 1 {
		t.Fatalf("审计 confirmations 数 = %d", len(confs))
	}
	conf := confs[0].(map[string]any)
	if conf["approvalId"] != "req-1|1" || conf["allow"] != true || conf["method"] != "POST" || conf["reason"] != "allowed" {
		t.Fatalf("审计确认明细错误: %v", conf)
	}
	// 接入哈希链：chain_seq/prev_hash/hash 非空且哈希 64 位十六进制。
	if row["chain_seq"] == nil || row["prev_hash"] == nil || row["hash"] == nil || len(row["hash"].(string)) != 64 {
		t.Fatalf("审计未接入哈希链: chain_seq=%v prev=%v hash=%v", row["chain_seq"], row["prev_hash"], row["hash"])
	}

	// 域级授权审计：kind = browser_grant，含 origin 与授权时间。
	grantAt := now.Add(-5 * time.Second)
	grant := BrowserAuditRecord{
		Kind: BrowserAuditKindGrant, Action: "grant", Outcome: browserOutcomeOK, At: grantAt, UserID: user,
		TaskID: "task-42", SessionID: "sess-public-1", Origin: "https://crm.example.com", URL: "https://crm.example.com",
		GrantedAt: grantAt, Script: script, ScriptSHA256: sha,
		Result: json.RawMessage(`{"granted":true,"origin":"https://crm.example.com"}`),
	}
	if err := e.svc.AppendBrowserAudit(ctx, grant); err != nil {
		t.Fatalf("AppendBrowserAudit(grant): %v", err)
	}
	grow := e.browserAuditRow(t, browserAuditCapabilityGrant, "")
	if grow["capability_id"] != browserAuditCapabilityGrant || grow["outcome"] != "ok" {
		t.Fatalf("grant 审计行错误: %v", grow)
	}
	gargs, _ := grow["args"].(map[string]any)
	if gargs["kind"] != "browser_grant" || gargs["origin"] != "https://crm.example.com" {
		t.Fatalf("grant 审计 args 错误: %v", gargs)
	}
	if gargs["grantedAt"] == "" || gargs["grantedAt"] == nil {
		t.Fatalf("grant 审计应含授权时间: %v", gargs)
	}
	gsummary, _ := grow["result_summary"].(map[string]any)
	gres, _ := gsummary["result"].(map[string]any)
	if gres["granted"] != true || gsummary["origin"] != "https://crm.example.com" || gsummary["grantedAt"] == nil {
		t.Fatalf("grant 审计 result_summary 错误: %v", gsummary)
	}
	if grow["chain_seq"] == nil {
		t.Fatal("grant 审计未接入哈希链")
	}

	// 失败动作审计：errorCode/errorMessage 进入 result_summary；结果与完整脚本仍保留。
	errRec := BrowserAuditRecord{
		Kind: BrowserAuditKindAction, Action: "evaluate", Outcome: browserOutcomeError, At: now.Add(time.Second), UserID: user,
		TaskID: "task-42", SessionID: "sess-public-1", Origin: "https://crm.example.com", URL: "https://crm.example.com/slow",
		TabID: 12, RequestID: "req-err", Script: script, ScriptSHA256: sha,
		Result: json.RawMessage(`{"ok":false,"error":{"code":"timeout"}}`), ErrorCode: "timeout", ErrorMessage: "脚本执行超时", DurationMS: 30000,
	}
	if err := e.svc.AppendBrowserAudit(ctx, errRec); err != nil {
		t.Fatalf("AppendBrowserAudit(error): %v", err)
	}
	erow := e.browserAuditRow(t, browserAuditCapabilityEvaluate, "req-err")
	esummary, _ := erow["result_summary"].(map[string]any)
	if erow["outcome"] != "error" || esummary["errorCode"] != "timeout" || esummary["errorMessage"] != "脚本执行超时" {
		t.Fatalf("失败审计字段错误: outcome=%v summary=%v", erow["outcome"], esummary)
	}

	// 审计链校验必须通过（AppendBrowserAudit 走 store.AppendAudit 哈希链）。
	var report *store.ChainReport
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		report, err = store.VerifyAuditChain(ctx, tx, store.PlatformAuditChain(), store.VerifyOptions{})
		return err
	})
	if report == nil || !report.OK() {
		t.Fatalf("平台审计链校验失败: %+v", report)
	}

	// 非法记录：拒绝写入（fail-closed）。
	before := e.count(t, `SELECT count(*) FROM platform.audit`)
	bad := []BrowserAuditRecord{
		{Kind: "bogus", Action: "evaluate", Outcome: browserOutcomeOK, UserID: user},
		{Kind: BrowserAuditKindAction, Action: "evaluate", Outcome: "weird", UserID: user},
		{Kind: BrowserAuditKindAction, Action: "evaluate", Outcome: browserOutcomeOK, UserID: uuid.Nil},
		{Kind: BrowserAuditKindAction, Action: "evaluate", Outcome: browserOutcomeOK, UserID: user, Result: json.RawMessage(`{bad`)},
		{Kind: BrowserAuditKindGrant, Action: "grant", Outcome: browserOutcomeOK, UserID: user, Origin: "https://x.example", GrantedAt: time.Time{}},
	}
	for i, rec := range bad {
		if err := e.svc.AppendBrowserAudit(ctx, rec); err == nil {
			t.Errorf("非法审计记录 #%d 应报错: %+v", i, rec)
		}
	}
	if after := e.count(t, `SELECT count(*) FROM platform.audit`); after != before {
		t.Fatalf("非法审计记录不应写入: %d → %d", before, after)
	}
}

// ---------------------------------------------------------------------------
// 示例契约（等价于 registry.CheckExamples；待 lead 将 browserSpecs 接入 specs.go 后由 TestContractAllSpecs 覆盖）
// ---------------------------------------------------------------------------

func TestBrowserSpecsExamples(t *testing.T) {
	e, _ := newBrowserTestEnv(t)
	e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingBrowserSiteBlocklist)
	p := e.admin
	e.seedBrowserDeviceExample(t, p.UserID)
	for _, sp := range e.svc.browserSpecs() {
		t.Run(sp.ID, func(t *testing.T) {
			checkExamples(t, sp, p)
		})
	}
}

// toStrings 把 JSON 数组解成 []string。
func toStrings(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("不是字符串数组: %v（%s）", err, b)
	}
	return out
}

// 浏览器黑名单只能经 platform.browser.policy.set 修改：settings.update/settings 批量写入必须只读拒绝，
// 防止绕过归一化与向已连接会话推送（审计高风险）。
func TestBrowserSiteBlocklistSettingsUpdateReadOnly(t *testing.T) {
	e, _ := newBrowserTestEnv(t)
	for _, tc := range []struct {
		cap  string
		args map[string]any
	}{
		{"platform.settings.update", map[string]any{"key": SettingBrowserSiteBlocklist, "value": []string{"*.example.com"}}},
		{"platform.settings.update", map[string]any{"values": map[string]any{SettingBrowserSiteBlocklist: []string{"*.example.com"}}}},
	} {
		_, err := e.invoke(t, e.admin, tc.cap, tc.args)
		wantCode(t, err, contract.CodeValidationFailed)
	}
}

// ADR-499：结构化页面动作在活动时间线中记为 page_<动作>（ADR-471），活动查询的输出 Schema 必须接受，
// 否则只要时间线里有一条页面动作，整页活动都查询失败。
func TestBrowserActivityPageActions(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	uA := e.seedUser(t, uniq("browser_act_page"))
	at := time.Now().UTC().Truncate(time.Second)
	var items []BrowserActivityItem
	for i, a := range []string{"read", "screenshot", "wait", "click", "type", "select", "press", "scroll", "back", "close"} {
		items = append(items, BrowserActivityItem{At: at.Add(-time.Duration(i) * time.Second), SessionID: "sess-1", Action: "page_" + a,
			URL: "https://crm.example.com/app", Origin: "https://crm.example.com", Result: json.RawMessage(`{}`), Outcome: "ok", TabID: 7})
	}
	fake.activityPage = BrowserActivityPage{Items: items}
	out := e.mustBrowserInvoke(t, principal(uA), "platform.browser.activity", map[string]any{})
	if got, _ := out["items"].([]any); len(got) != len(items) {
		t.Fatalf("activity.items = %#v", out["items"])
	}
}
