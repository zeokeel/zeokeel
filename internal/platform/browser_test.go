package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func TestBrowserDefaultSiteBlocklist(t *testing.T) {
	def := DefaultBrowserSiteBlocklist()
	if len(def) == 0 || len(def) > 1000 {
		t.Fatalf("默认黑名单条数 = %d", len(def))
	}
	// 默认必须覆盖银行、支付、政府三类站点（第 20.6.5 节）。
	var hasBank, hasPay, hasGov bool
	for _, h := range def {
		if strings.Contains(h, "icbc") || strings.Contains(h, "bank") {
			hasBank = true
		}
		if strings.Contains(h, "alipay") || strings.Contains(h, "paypal") || strings.Contains(h, "unionpay") {
			hasPay = true
		}
		if strings.Contains(h, "gov") {
			hasGov = true
		}
	}
	if !hasBank || !hasPay || !hasGov {
		t.Fatalf("默认黑名单未覆盖银行/支付/政府: bank=%v pay=%v gov=%v", hasBank, hasPay, hasGov)
	}
	// 默认列表自身必须通过校验且已归一化。
	norm, err := NormalizeBrowserSiteBlocklist(def)
	if err != nil {
		t.Fatalf("默认黑名单不合法: %v", err)
	}
	if strings.Join(norm, ",") != strings.Join(def, ",") {
		t.Fatal("默认黑名单应已归一化")
	}
	// 返回副本：调用方修改不影响默认值。
	def[0] = "mutated.example"
	if DefaultBrowserSiteBlocklist()[0] == "mutated.example" {
		t.Fatal("DefaultBrowserSiteBlocklist 应返回副本")
	}
	// 硬禁止项只读展示（与扩展 protocol.js 的 FORBIDDEN_PREFIXES 一致）。
	hard := BrowserHardForbidden()
	want := []string{"chrome://", "chrome-extension://", "chrome-untrusted://", "chrome-search://", "devtools://", "edge://", "view-source:", "file://", "about:", "javascript:", "data:", "blob:"}
	if strings.Join(hard, ",") != strings.Join(want, ",") {
		t.Fatalf("硬禁止项 = %v，want %v", hard, want)
	}
	hard[0] = "mutated"
	if BrowserHardForbidden()[0] == "mutated" {
		t.Fatal("BrowserHardForbidden 应返回副本")
	}
}

func TestNormalizeBrowserSiteBlocklist(t *testing.T) {
	valid := []struct {
		name string
		in   []string
		want []string
	}{
		{"主机名", []string{"example.com"}, []string{"example.com"}},
		{"后缀", []string{"*.example.com"}, []string{"*.example.com"}},
		{"大写与尾点归一", []string{"Example.COM."}, []string{"example.com"}},
		{"去重保序", []string{"*.Bank.Example.COM", "example.com", "example.com"}, []string{"*.bank.example.com", "example.com"}},
		{"空数组合法", []string{}, []string{}},
		{"单标签", []string{"localhost"}, []string{"localhost"}},
		{"IPv4", []string{"127.0.0.1"}, []string{"127.0.0.1"}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeBrowserSiteBlocklist(tc.in)
			if err != nil {
				t.Fatalf("NormalizeBrowserSiteBlocklist(%v): %v", tc.in, err)
			}
			if got == nil {
				t.Fatal("归一化结果不能为 nil（必须序列化为 []）")
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	// IDN 转 punycode，与扩展的 hostnameOf 归一化方向一致。
	got, err := NormalizeBrowserSiteBlocklist([]string{"例子.测试"})
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0], "xn--") {
		t.Fatalf("IDN 应转 punycode: %v, %v", got, err)
	}

	invalid := []struct {
		name string
		in   []string
	}{
		{"nil 非法", nil},
		{"空串", []string{""}},
		{"只有通配", []string{"*"}},
		{"通配后为空", []string{"*."}},
		{"带 scheme", []string{"https://example.com"}},
		{"带路径", []string{"example.com/path"}},
		{"带端口", []string{"example.com:443"}},
		{"带用户信息", []string{"user@example.com"}},
		{"带查询", []string{"example.com?x=1"}},
		{"带片段", []string{"example.com#x"}},
		{"通配在中间", []string{"a.*.example.com"}},
		{"空白", []string{"exa mple.com"}},
		{"空标签", []string{"a..b"}},
		{"前导点", []string{".example.com"}},
		{"标签前导连字符", []string{"-bad.example.com"}},
		{"标签尾随连字符", []string{"bad-.example.com"}},
		{"file 协议", []string{"file://"}},
		{"控制字符", []string{"exa\x00mple.com"}},
		{"超长标签", []string{strings.Repeat("a", 64) + ".com"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NormalizeBrowserSiteBlocklist(tc.in); err == nil {
				t.Fatalf("NormalizeBrowserSiteBlocklist(%v) 应报错", tc.in)
			}
		})
	}
	// ≤1000 条上限。
	entries := make([]string, 1000)
	for i := range entries {
		entries[i] = "h" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + ".example.com"
	}
	if _, err := NormalizeBrowserSiteBlocklist(entries); err != nil {
		t.Fatalf("恰好 1000 条应合法: %v", err)
	}
	entries = append(entries, "extra.example.com")
	if _, err := NormalizeBrowserSiteBlocklist(entries); err == nil {
		t.Fatal("1001 条应报错")
	}
}

func TestParseBrowserSiteBlocklist(t *testing.T) {
	got, err := ParseBrowserSiteBlocklist(json.RawMessage(`["*.Example.COM.", "example.org"]`))
	if err != nil || strings.Join(got, ",") != "*.example.com,example.org" {
		t.Fatalf("ParseBrowserSiteBlocklist = %v, %v", got, err)
	}
	if got, err := ParseBrowserSiteBlocklist(json.RawMessage(`[]`)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("空数组应合法且非 nil: %#v, %v", got, err)
	}
	for _, raw := range []string{`null`, `"example.com"`, `{"a":1}`, `[1]`, `["https://x"]`, `[null]`} {
		if _, err := ParseBrowserSiteBlocklist(json.RawMessage(raw)); err == nil {
			t.Errorf("ParseBrowserSiteBlocklist(%s) 应报错", raw)
		}
	}
}

func TestBrowserSpecsStatic(t *testing.T) {
	svc := &Service{}
	specs := svc.browserSpecs()
	wantIDs := []string{
		"platform.browser.activity",
		"platform.browser.confirmation.decide",
		"platform.browser.confirmation.list",
		"platform.browser.policy.get",
		"platform.browser.policy.set",
		"platform.browser.session.start",
		"platform.browser.session.stop",
		"platform.browser.pair.start",
		"platform.browser.device.list",
		"platform.browser.device.revoke",
		"platform.browser.admin.overview",
	}
	if len(specs) != len(wantIDs) {
		t.Fatalf("浏览器能力数 = %d，want %d", len(specs), len(wantIDs))
	}
	byID := map[string]contract.CapabilitySpec{}
	for _, sp := range specs {
		byID[sp.ID] = sp
		for _, err := range contracttest.CheckSpecStatic(sp) {
			t.Errorf("静态检查失败: %v", err)
		}
	}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Errorf("缺少能力 %s", id)
		}
	}
	// 规格 10.13：session.start 返回 {sessionId, connectUrl, expiresAt}；按 lead 决定另返回一次性 token。
	start := byID["platform.browser.session.start"]
	if start.Kind != contract.KindMutation || start.Risk != contract.RiskMedium || start.Confirm != contract.ConfirmNone {
		t.Fatalf("session.start 风险/确认策略错误: %+v", start)
	}
	if strings.Join(start.SecretOutput, ",") != "token" {
		t.Fatalf("session.start.SecretOutput = %v，want [token]", start.SecretOutput)
	}
	if !start.Expose.UI || start.Expose.MCP {
		t.Fatalf("session.start 仅应暴露给界面（token 不能进 MCP）: %+v", start.Expose)
	}
	for _, key := range []string{`"sessionId"`, `"token"`, `"connectUrl"`, `"expiresAt"`, `"taskId"`, `"userId"`} {
		if !strings.Contains(string(start.Input)+string(start.Output), key) {
			t.Errorf("session.start 缺少字段 %s", key)
		}
	}
	// stop：自助、无需人工确认；activity：items 对象输出；policy.get/set 平台管理员默认要求。
	stop := byID["platform.browser.session.stop"]
	if stop.Kind != contract.KindMutation || stop.Confirm != contract.ConfirmNone || stop.Risk != contract.RiskLow {
		t.Fatalf("session.stop 风险/确认策略错误: %+v", stop)
	}
	if !strings.Contains(string(stop.Input), `"sessionId"`) || !strings.Contains(string(stop.Output), `"stopped"`) {
		t.Fatalf("session.stop 输入/输出缺字段: %s / %s", stop.Input, stop.Output)
	}
	act := byID["platform.browser.activity"]
	if act.Kind != contract.KindQuery || !strings.Contains(string(act.Output), `"items"`) || !strings.Contains(string(act.Output), `"nextCursor"`) {
		t.Fatalf("activity 输出应为 {items, nextCursor?}: %s", act.Output)
	}
	for _, key := range []string{`"at"`, `"action"`, `"url"`, `"result"`, `"taskId"`, `"scriptSummary"`, `"scriptSha256"`} {
		if !strings.Contains(string(act.Output), key) {
			t.Errorf("activity 输出项缺少字段 %s", key)
		}
	}
	if act.Expose.MCP != true || act.Expose.UI != true {
		t.Fatalf("activity 应暴露给 UI 与 MCP: %+v", act.Expose)
	}
	polGet := byID["platform.browser.policy.get"]
	if polGet.Kind != contract.KindQuery || !strings.Contains(string(polGet.Output), `"siteBlocklist"`) || !strings.Contains(string(polGet.Output), `"hardForbidden"`) {
		t.Fatalf("policy.get 输出缺字段: %s", polGet.Output)
	}
	// 确认中心：list/decide 均为仅界面（hidden + 仅 ChannelUI，与 confirmation.view/decide 一致）。
	for _, id := range []string{"platform.browser.confirmation.list", "platform.browser.confirmation.decide"} {
		sp := byID[id]
		if sp.Tier != contract.TierHidden || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s 应为仅界面 hidden 能力: tier=%s expose=%+v", id, sp.Tier, sp.Expose)
		}
		if sp.Authorize == nil {
			t.Errorf("%s 应限制仅 ChannelUI", id)
			continue
		}
		args := json.RawMessage(`{}`)
		mcpP := &contract.Principal{UserID: uuid.Must(uuid.NewV7()), Channel: contract.ChannelMCP}
		uiP := &contract.Principal{UserID: uuid.Must(uuid.NewV7()), Channel: contract.ChannelUI}
		if err := sp.Authorize(context.Background(), mcpP, args); err == nil {
			t.Errorf("%s 应拒绝 MCP 通道", id)
		}
		if err := sp.Authorize(context.Background(), uiP, args); err != nil {
			t.Errorf("%s 应允许 UI 通道: %v", id, err)
		}
	}
	confirmList := byID["platform.browser.confirmation.list"]
	if confirmList.Kind != contract.KindQuery || confirmList.Confirm != contract.ConfirmNone {
		t.Fatalf("confirmation.list 应为 query/无确认: %+v", confirmList)
	}
	for _, key := range []string{`"id"`, `"kind"`, `"sessionId"`, `"taskId"`, `"origin"`, `"url"`, `"method"`, `"resourceType"`, `"tabId"`, `"script"`, `"scriptSha256"`, `"createdAt"`, `"expiresAt"`} {
		if !strings.Contains(string(confirmList.Output), key) {
			t.Errorf("confirmation.list 输出缺少字段 %s", key)
		}
	}
	if !strings.Contains(string(confirmList.Output), `"domain_grant"`) || !strings.Contains(string(confirmList.Output), `"network_request"`) {
		t.Errorf("confirmation.list 输出 kind 枚举缺值: %s", confirmList.Output)
	}
	confirmDecide := byID["platform.browser.confirmation.decide"]
	if confirmDecide.Kind != contract.KindMutation || confirmDecide.Risk != contract.RiskMedium || confirmDecide.Confirm != contract.ConfirmNone {
		t.Fatalf("confirmation.decide 应为 medium+无二次确认（本身就是用户决定）: %+v", confirmDecide)
	}
	for _, key := range []string{`"id"`, `"allow"`} {
		if !strings.Contains(string(confirmDecide.Input), key) {
			t.Errorf("confirmation.decide 输入缺少字段 %s", key)
		}
	}
	for _, key := range []string{`"status"`, `"allowed"`, `"denied"`, `"expired"`} {
		if !strings.Contains(string(confirmDecide.Output), key) {
			t.Errorf("confirmation.decide 输出缺少字段/枚举 %s", key)
		}
	}
	polSet := byID["platform.browser.policy.set"]
	if polSet.Kind != contract.KindMutation || polSet.Risk != contract.RiskHigh || polSet.Confirm != contract.ConfirmHuman {
		t.Fatalf("policy.set 应为高风险+人工确认: %+v", polSet)
	}
	if !strings.Contains(string(polSet.Input), `"siteBlocklist"`) || !strings.Contains(string(polSet.Input), `"restoreDefault"`) {
		t.Fatalf("policy.set 输入缺字段: %s", polSet.Input)
	}

	// 示例输入/输出都要通过各自的 JSON Schema。
	for _, sp := range specs {
		in, err := contracttest.CompileSchema(sp.ID+"/in", sp.Input)
		if err != nil {
			t.Fatalf("%s inputSchema: %v", sp.ID, err)
		}
		out, err := contracttest.CompileSchema(sp.ID+"/out", sp.Output)
		if err != nil {
			t.Fatalf("%s outputSchema: %v", sp.ID, err)
		}
		for i, ex := range sp.Examples {
			if err := contracttest.ValidateJSON(in, ex.Input); err != nil {
				t.Errorf("%s 示例 %d 输入不合法: %v", sp.ID, i, err)
			}
			if len(ex.Output) > 0 {
				if err := contracttest.ValidateJSON(out, ex.Output); err != nil {
					t.Errorf("%s 示例 %d 输出不合法: %v", sp.ID, i, err)
				}
			}
		}
	}
}

func TestBrowserAuthorizationRequirements(t *testing.T) {
	// 授权要求（第 8.11.1 节 / authz.go）：policy.get/confirmation.* 任何已登录用户；policy.set 仍仅平台管理员；
	// session.* 与 activity 已登录（本人/管理员范围由 handler 校验）。
	cases := map[string]Requirement{
		"platform.browser.policy.get":          RequireLoggedIn,
		"platform.browser.policy.set":          RequirePlatformAdmin,
		"platform.browser.session.start":       RequireLoggedIn,
		"platform.browser.session.stop":        RequireLoggedIn,
		"platform.browser.activity":            RequireLoggedIn,
		"platform.browser.confirmation.list":   RequireLoggedIn,
		"platform.browser.confirmation.decide": RequireLoggedIn,
	}
	for id, want := range cases {
		if got := RequirementFor(id); got != want {
			t.Errorf("RequirementFor(%s) = %v，want %v", id, got, want)
		}
	}
}

func TestParseBrowserActivityCursor(t *testing.T) {
	if n, err := parseBrowserActivityCursor(""); err != nil || n != 0 {
		t.Fatalf("空 cursor = %d, %v", n, err)
	}
	if n, err := parseBrowserActivityCursor("42"); err != nil || n != 42 {
		t.Fatalf("cursor 42 = %d, %v", n, err)
	}
	for _, bad := range []string{"0", "-1", "abc", "1.5", "999999999999999999999999999"} {
		if _, err := parseBrowserActivityCursor(bad); err == nil {
			t.Errorf("cursor %q 应报错", bad)
		}
	}
}

// ---------------------------------------------------------------------------
// 平台能力测试用假 BrowserBridge（ARCH 禁止 platform import internal/browser）
// ---------------------------------------------------------------------------

type fakeBrowserStopCall struct {
	sessionID string
	actor     uuid.UUID
	admin     bool
}

type fakeBrowserBridge struct {
	mu sync.Mutex

	startInfo BrowserSessionInfo
	startErr  error
	startReqs []BrowserSessionStart

	owners    map[string]uuid.UUID // sessionId → 所有者；用于模拟桥内所有权校验
	stopAllow map[string]bool      // 显式覆盖 StopSession 结果（用于模拟不存在）
	stopCalls []fakeBrowserStopCall

	stopUserCalls []uuid.UUID
	stopUserCount int

	activityPage    BrowserActivityPage
	activityErr     error
	activityFilters []BrowserActivityFilter

	appliedPolicies [][]string
	applyErr        error

	// 确认中心（browser.confirmation.*）
	confirmations    []BrowserConfirmation
	confirmListErr   error
	confirmListUsers []uuid.UUID
	decideCalls      []fakeBrowserDecideCall
	decideFound      bool // 默认 true；未知/不存在用 decideNotFound 逐个覆盖
	decideStatus     BrowserConfirmationStatus
	decideStatusByID map[string]BrowserConfirmationStatus
	decideOwners     map[string]uuid.UUID // id → 所有者；非所有者决定按 found=false 处理
	decideNotFound   map[string]bool
	decided          map[string]BrowserConfirmationStatus // 已决状态：重复 decide 幂等返回（不翻转）
	decideErr        error

	// 长期配对与 Agent 浏览器工具（BrowserDevices，ADR-191、193）
	pairErr      error
	pairUsers    []uuid.UUID
	conns        []BrowserConnection
	disconnected []uuid.UUID
	enabledCalls []bool
	evalReqs     []BrowserEvaluate
	evalErr      error
	openReqs     []string

	// 结构化页面动作（BrowserPageActor，ADR-471）；pageFn 为空时返回空 data。
	pageReqs []BrowserPageAction
	pageFn   func(BrowserPageAction) (BrowserPageActionResult, error)
}

type fakeBrowserDecideCall struct {
	userID uuid.UUID
	id     string
	allow  bool
}

func newFakeBrowserBridge() *fakeBrowserBridge {
	return &fakeBrowserBridge{
		startInfo: BrowserSessionInfo{
			SessionID:  "sess-fake-1",
			Token:      "zbt_fake_secret_token_value",
			ConnectURL: "wss://paas.example.com/browser/bridge?session=sess-fake-1",
			ExpiresAt:  time.Now().Add(30 * time.Minute),
		},
		owners:           map[string]uuid.UUID{},
		stopAllow:        map[string]bool{},
		decideFound:      true,
		decideStatusByID: map[string]BrowserConfirmationStatus{},
		decideOwners:     map[string]uuid.UUID{},
		decideNotFound:   map[string]bool{},
		decided:          map[string]BrowserConfirmationStatus{},
	}
}

func (f *fakeBrowserBridge) StartSession(_ context.Context, req BrowserSessionStart) (BrowserSessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startReqs = append(f.startReqs, req)
	if f.startErr != nil {
		return BrowserSessionInfo{}, f.startErr
	}
	return f.startInfo, nil
}

func (f *fakeBrowserBridge) StopSession(_ context.Context, sessionID string, actor uuid.UUID, actorIsPlatformAdmin bool) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls = append(f.stopCalls, fakeBrowserStopCall{sessionID: sessionID, actor: actor, admin: actorIsPlatformAdmin})
	if allow, ok := f.stopAllow[sessionID]; ok {
		return allow, nil
	}
	if owner, ok := f.owners[sessionID]; ok {
		return owner == actor || actorIsPlatformAdmin, nil
	}
	return true, nil
}

func (f *fakeBrowserBridge) StopUserSessions(_ context.Context, userID uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopUserCalls = append(f.stopUserCalls, userID)
	return f.stopUserCount, nil
}

func (f *fakeBrowserBridge) Activity(_ context.Context, filter BrowserActivityFilter) (BrowserActivityPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activityFilters = append(f.activityFilters, filter)
	if f.activityErr != nil {
		return BrowserActivityPage{}, f.activityErr
	}
	return f.activityPage, nil
}

func (f *fakeBrowserBridge) ApplyPolicy(_ context.Context, blockedHosts []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appliedPolicies = append(f.appliedPolicies, append([]string(nil), blockedHosts...))
	return f.applyErr
}

func (f *fakeBrowserBridge) ListBrowserConfirmations(_ context.Context, userID uuid.UUID) ([]BrowserConfirmation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmListUsers = append(f.confirmListUsers, userID)
	if f.confirmListErr != nil {
		return nil, f.confirmListErr
	}
	out := make([]BrowserConfirmation, 0, len(f.confirmations))
	for _, c := range f.confirmations {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeBrowserBridge) DecideBrowserConfirmation(_ context.Context, userID uuid.UUID, id string, allow bool) (BrowserConfirmationStatus, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decideCalls = append(f.decideCalls, fakeBrowserDecideCall{userID: userID, id: id, allow: allow})
	if f.decideErr != nil {
		return "", false, f.decideErr
	}
	if f.decideNotFound[id] {
		return "", false, nil
	}
	if owner, ok := f.decideOwners[id]; ok && owner != userID {
		return "", false, nil // 非本人：按不存在处理
	}
	if !f.decideFound {
		return "", false, nil
	}
	// 已决（含预置终态）幂等返回当前状态：重复 decide 不翻转、不二次放行；allow 仍原样记录到 decideCalls 供断言。
	if st, ok := f.decideStatusByID[id]; ok {
		f.decided[id] = st
		return st, true, nil
	}
	if st, ok := f.decided[id]; ok {
		return st, true, nil
	}
	if f.decideStatus != "" {
		f.decided[id] = f.decideStatus
		return f.decideStatus, true, nil
	}
	st := BrowserConfirmationDenied
	if allow {
		st = BrowserConfirmationAllowed
	}
	f.decided[id] = st
	return st, true, nil
}

func (f *fakeBrowserBridge) startReqCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.startReqs)
}

func (f *fakeBrowserBridge) lastPolicy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.appliedPolicies) == 0 {
		return nil
	}
	return append([]string(nil), f.appliedPolicies[len(f.appliedPolicies)-1]...)
}

var _ BrowserBridge = (*fakeBrowserBridge)(nil)
