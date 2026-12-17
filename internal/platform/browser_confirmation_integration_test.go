package platform

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 浏览器确认中心能力（task-10）：platform.browser.confirmation.list / decide。
// 队列与等待/唤醒语义在 internal/browser（ConfirmationQueue）、cmd（browserRuntime）与 WSS 链路测试覆盖；
// 本文件覆盖平台能力层的字段映射、本人范围、not_found/幂等/过期输出、审计与 Schema/示例契约。

func testBrowserConfirmation(kind string, user uuid.UUID, id string, at time.Time) BrowserConfirmation {
	script := "const c = document.cookie"
	if kind == BrowserConfirmationKindNetworkRequest {
		script = "fetch('/api/orders', {method:'POST'})"
	}
	sha := hashOf([]byte(script))
	c := BrowserConfirmation{
		ID: id, Kind: kind, UserID: user, SessionID: "sess-1", Origin: "https://crm.example.com",
		Script: script, ScriptSHA256: sha, CreatedAt: at, ExpiresAt: at.Add(20 * time.Second),
	}
	if kind == BrowserConfirmationKindDomainGrant {
		c.URL = "https://crm.example.com"
		c.TabID = 7
	} else {
		c.URL = "https://crm.example.com/api/orders"
		c.Method = "POST"
		c.ResourceType = "XHR"
		c.TabID = 12
		c.TaskID = "task-9"
	}
	return c
}

func TestBrowserConfirmationList(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	uA := e.seedUser(t, uniq("browser_conf_a"))
	uB := e.seedUser(t, uniq("browser_conf_b"))
	uC := e.seedUser(t, uniq("browser_conf_c"))
	at := time.Now().UTC().Truncate(time.Millisecond)
	domain := testBrowserConfirmation(BrowserConfirmationKindDomainGrant, uA, "bconf_10000000-0000-7000-8000-000000000001", at)
	domain.TaskID = "task-1"
	network := testBrowserConfirmation(BrowserConfirmationKindNetworkRequest, uA, "sess-1:r-1|1", at.Add(time.Second))
	other := testBrowserConfirmation(BrowserConfirmationKindDomainGrant, uB, "bconf_20000000-0000-7000-8000-000000000002", at)
	fake.confirmations = []BrowserConfirmation{domain, network, other}
	pA, pB, pC := principal(uA), principal(uB), principal(uC)

	// 只返回当前登录用户本人的待确认（fake 按 userID 过滤，验证 handler 传入的是调用者）；
	// 普通登录用户即可读取（无需平台管理员）。
	out := e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.list", map[string]any{})
	if got := fake.confirmListUsers[len(fake.confirmListUsers)-1]; got != uA {
		t.Fatalf("list 应查询当前用户 %v，实际传 %v", uA, got)
	}
	items, ok := out["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items = %#v，want 2 条（仅本人）", out["items"])
	}
	first := items[0].(map[string]any)
	if first["id"] != domain.ID || first["kind"] != BrowserConfirmationKindDomainGrant || first["sessionId"] != "sess-1" ||
		first["taskId"] != "task-1" || first["origin"] != "https://crm.example.com" || first["url"] != "https://crm.example.com" ||
		first["script"] != domain.Script || first["scriptSha256"] != domain.ScriptSHA256 || first["tabId"] != float64(7) {
		t.Fatalf("domain_grant 项字段错误: %v", first)
	}
	if _, has := first["method"]; has {
		t.Fatalf("domain_grant 不应带 method: %v", first)
	}
	if _, has := first["resourceType"]; has {
		t.Fatalf("domain_grant 不应带 resourceType: %v", first)
	}
	if first["createdAt"] == "" || first["expiresAt"] == "" {
		t.Fatalf("缺 createdAt/expiresAt: %v", first)
	}
	second := items[1].(map[string]any)
	if second["id"] != network.ID || second["kind"] != BrowserConfirmationKindNetworkRequest || second["url"] != "https://crm.example.com/api/orders" ||
		second["method"] != "POST" || second["resourceType"] != "XHR" || second["tabId"] != float64(12) || second["taskId"] != "task-9" {
		t.Fatalf("network_request 项字段错误: %v", second)
	}
	// 不返回 userId 等内部字段。
	rawItems := mustJSONText(t, out["items"])
	if strings.Contains(rawItems, "userId") || strings.Contains(rawItems, "UserID") || strings.Contains(rawItems, "approvalId") {
		t.Fatalf("list 输出泄露内部字段: %s", rawItems)
	}

	// 其他用户只看到自己的；未决为空时 items 必须是 []。
	outB := e.mustBrowserInvoke(t, pB, "platform.browser.confirmation.list", map[string]any{})
	itemsB := outB["items"].([]any)
	if len(itemsB) != 1 || itemsB[0].(map[string]any)["id"] != other.ID {
		t.Fatalf("uB items = %v", itemsB)
	}
	outC := e.mustBrowserInvoke(t, pC, "platform.browser.confirmation.list", map[string]any{})
	if raw, _ := json.Marshal(outC["items"]); string(raw) != "[]" {
		t.Fatalf("无待确认时 items 应为 []: %s", raw)
	}

	// 平台管理员也只看本人（没有 userId 参数，不能越权看他人）。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.confirmation.list", map[string]any{})
	if got := fake.confirmListUsers[len(fake.confirmListUsers)-1]; got != e.admin.UserID {
		t.Fatalf("管理员 list 默认应查本人，实际传 %v", got)
	}

	// Bridge 错误 → unavailable。
	fake.mu.Lock()
	fake.confirmListErr = errors.New("队列不可用")
	fake.mu.Unlock()
	if _, err := e.browserInvoke(t, pA, "platform.browser.confirmation.list", map[string]any{}); err == nil {
		t.Fatal("应报错")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("错误码 = %s，want unavailable", ce.Code)
	}
}

func TestBrowserConfirmationListWithoutBridge(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("browser_conf_nobridge"))
	if _, err := e.browserInvoke(t, principal(u), "platform.browser.confirmation.list", map[string]any{}); err == nil {
		t.Fatal("未注入 Bridge 应返回 unavailable")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("错误码 = %s，want unavailable", ce.Code)
	}
	if _, err := e.browserInvoke(t, principal(u), "platform.browser.confirmation.decide", map[string]any{"id": "bconf_x", "allow": true}); err == nil {
		t.Fatal("未注入 Bridge 应返回 unavailable")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("decide 错误码 = %s，want unavailable", ce.Code)
	}
}

func TestBrowserConfirmationDecide(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	uA := e.seedUser(t, uniq("browser_dec_a"))
	uB := e.seedUser(t, uniq("browser_dec_b"))
	pA := principal(uA)
	fake.mu.Lock()
	fake.decideOwners["bconf_owner_a"] = uA
	fake.decideOwners["bconf_owner_b"] = uB
	fake.decideNotFound["ghost"] = true
	fake.decideStatusByID["bconf_expired"] = BrowserConfirmationExpired
	fake.mu.Unlock()

	// 允许：仅本人可决定，返回 {id,status}；写能力审计（args 仅 id/allow，不含脚本）。
	res := e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "bconf_owner_a", "allow": true})
	if res["id"] != "bconf_owner_a" || res["status"] != string(BrowserConfirmationAllowed) {
		t.Fatalf("decide allow 结果错误: %v", res)
	}
	call := fake.decideCalls[len(fake.decideCalls)-1]
	if call.userID != uA || call.id != "bconf_owner_a" || !call.allow {
		t.Fatalf("DecideBrowserConfirmation 调用参数错误: %+v", call)
	}
	row := e.browserAuditRow(t, browserAuditCapabilityConfirmationDecide, "")
	if row["outcome"] != "ok" || row["user_id"] != uA.String() {
		t.Fatalf("decide 审计行错误: %v", row)
	}
	args, _ := row["args"].(map[string]any)
	if args["id"] != "bconf_owner_a" || args["allow"] != true {
		t.Fatalf("decide 审计 args 错误: %v", args)
	}
	summary, _ := row["result_summary"].(map[string]any)
	if summary["id"] != "bconf_owner_a" || summary["status"] != string(BrowserConfirmationAllowed) {
		t.Fatalf("decide 审计摘要错误: %v", summary)
	}
	if strings.Contains(mustJSONText(t, args), "script") {
		t.Fatalf("decide 审计不应包含脚本: %v", args)
	}

	// 拒绝 + 幂等：已允许后再次调用（即使 allow=false）仍返回 allowed，不翻转、不重复放行。
	res = e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "bconf_owner_a", "allow": false})
	if res["status"] != string(BrowserConfirmationAllowed) {
		t.Fatalf("已决重复调用应幂等返回 allowed: %v", res)
	}
	call = fake.decideCalls[len(fake.decideCalls)-1]
	if call.allow {
		t.Fatalf("第二次调用 allow=false 应原样传给 Bridge: %+v", call)
	}
	// 正常拒绝。
	res = e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "sess-1:r-1|1", "allow": false})
	if res["status"] != string(BrowserConfirmationDenied) {
		t.Fatalf("decide deny 结果错误: %v", res)
	}
	// 已过期：返回 {id,status:expired}（成功响应，便于前端展示已过期）。
	res = e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "bconf_expired", "allow": true})
	if res["id"] != "bconf_expired" || res["status"] != string(BrowserConfirmationExpired) {
		t.Fatalf("expired 结果错误: %v", res)
	}

	// 非本人 / 不存在：一律 not_found（不泄露存在性），且不写审计、不调用后续逻辑。
	auditBefore := e.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = $1`, uA)
	if _, err := e.browserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "bconf_owner_b", "allow": true}); err == nil {
		t.Fatal("非本人决定应返回 not_found")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("非本人错误码 = %s，want not_found", ce.Code)
	}
	if _, err := e.browserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "ghost", "allow": true}); err == nil {
		t.Fatal("不存在应返回 not_found")
	} else if ce := asErr(t, err); ce.Code != contract.CodeNotFound {
		t.Fatalf("不存在错误码 = %s，want not_found", ce.Code)
	}
	if after := e.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = $1`, uA); after != auditBefore {
		t.Fatalf("not_found 不应写审计: %d → %d", auditBefore, after)
	}

	// 幂等键：同一 idempotency_key 重放不再调用 Bridge、不重复写审计。
	keyArgs := map[string]any{"id": "sess-9:r-9|1", "allow": true, "idempotency_key": "browser-decide-key-1"}
	res = e.mustBrowserInvoke(t, pA, "platform.browser.confirmation.decide", keyArgs)
	if res["status"] != string(BrowserConfirmationAllowed) {
		t.Fatalf("decide = %v", res)
	}
	callsBefore := len(fake.decideCalls)
	res2, err := e.browserInvoke(t, pA, "platform.browser.confirmation.decide", keyArgs)
	if err != nil {
		t.Fatalf("重放 decide: %v", err)
	}
	if !res2.Replayed || mustJSON(t, res2.Value)["status"] != string(BrowserConfirmationAllowed) {
		t.Fatalf("重放结果错误: replayed=%v value=%v", res2.Replayed, res2.Value)
	}
	if len(fake.decideCalls) != callsBefore {
		t.Fatalf("重放不应再次调用 Bridge: %d → %d", callsBefore, len(fake.decideCalls))
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = $1 AND args->>'id' = $2`, browserAuditCapabilityConfirmationDecide, "sess-9:r-9|1"); n != 1 {
		t.Fatalf("幂等重放应只写 1 条 decide 审计，实际 %d", n)
	}

	// Bridge 错误 → unavailable。
	fake.mu.Lock()
	fake.decideErr = errors.New("队列不可用")
	fake.mu.Unlock()
	if _, err := e.browserInvoke(t, pA, "platform.browser.confirmation.decide", map[string]any{"id": "bconf_owner_a", "allow": true}); err == nil {
		t.Fatal("Bridge 错误应返回 unavailable")
	} else if ce := asErr(t, err); ce.Code != contract.CodeUnavailable {
		t.Fatalf("Bridge 错误码 = %s，want unavailable", ce.Code)
	}
}

func TestBrowserConfirmationDecideValidation(t *testing.T) {
	e, fake := newBrowserTestEnv(t)
	u := e.seedUser(t, uniq("browser_dec_val"))
	p := principal(u)

	cases := []struct {
		name string
		args map[string]any
		code contract.Code
	}{
		{"缺少 id", map[string]any{"allow": true}, contract.CodeInvalidInput},
		{"缺少 allow", map[string]any{"id": "bconf_1"}, contract.CodeInvalidInput},
		{"id 为空串", map[string]any{"id": "", "allow": true}, contract.CodeInvalidInput},
		{"id 超长", map[string]any{"id": strings.Repeat("a", 301), "allow": true}, contract.CodeInvalidInput},
		{"allow 非布尔", map[string]any{"id": "bconf_1", "allow": "yes"}, contract.CodeInvalidInput},
		{"id 全空白", map[string]any{"id": "   ", "allow": true}, contract.CodeValidationFailed},
		{"id 含控制字符", map[string]any{"id": "a\x00b", "allow": true}, contract.CodeValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.browserInvoke(t, p, "platform.browser.confirmation.decide", tc.args)
			if err == nil {
				t.Fatal("应报错")
			}
			if ce := asErr(t, err); ce.Code != tc.code {
				t.Fatalf("错误码 = %s，want %s（%v）", ce.Code, tc.code, err)
			}
		})
	}
	// 校验失败不得触达 Bridge，也不得写审计。
	if len(fake.decideCalls) != 0 {
		t.Fatalf("参数校验失败不应调用 Bridge: %+v", fake.decideCalls)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = $1 AND capability_id = $2`, u, browserAuditCapabilityConfirmationDecide); n != 0 {
		t.Fatalf("参数校验失败不应写 decide 审计，实际 %d", n)
	}

	// 不透明 id：含 ":"、"|"（逐次确认的 <sessionId>:<approvalId>）以及 bconf_ 前缀均可。
	for _, id := range []string{"sess-1:r-1|12.3", "bconf_10000000-0000-7000-8000-000000000001"} {
		out := e.mustBrowserInvoke(t, p, "platform.browser.confirmation.decide", map[string]any{"id": id, "allow": true})
		if out["id"] != id || out["status"] != string(BrowserConfirmationAllowed) {
			t.Fatalf("不透明 id %q 决定失败: %v", id, out)
		}
	}
}
