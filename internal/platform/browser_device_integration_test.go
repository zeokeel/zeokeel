package platform

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 长期配对与 Agent 浏览器工具的假实现（fakeBrowserBridge 同时实现 BrowserDevices）。
func (f *fakeBrowserBridge) StartPairing(_ context.Context, userID uuid.UUID) (BrowserPairing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pairUsers = append(f.pairUsers, userID)
	if f.pairErr != nil {
		return BrowserPairing{}, f.pairErr
	}
	return BrowserPairing{Code: "ABCD-EFGH", ExpiresAt: time.Now().Add(10 * time.Minute), BridgeURL: "wss://paas.example.com/browser/bridge"}, nil
}

func (f *fakeBrowserBridge) BrowserConnections(_ context.Context, userID uuid.UUID) []BrowserConnection {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []BrowserConnection
	for _, c := range f.conns {
		if userID == uuid.Nil || c.UserID == userID {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeBrowserBridge) DisconnectBrowserDevice(_ context.Context, id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnected = append(f.disconnected, id)
}

func (f *fakeBrowserBridge) SetBrowserEnabled(_ context.Context, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabledCalls = append(f.enabledCalls, enabled)
}

func (f *fakeBrowserBridge) ListBrowserTabs(context.Context, uuid.UUID, string) ([]BrowserTab, error) {
	return []BrowserTab{{TabID: 3, URL: "https://crm.example.com/", Title: "CRM", Active: true}}, nil
}

func (f *fakeBrowserBridge) OpenBrowserTab(_ context.Context, _ uuid.UUID, _ string, u, _ string) (BrowserTab, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openReqs = append(f.openReqs, u)
	return BrowserTab{TabID: 9, URL: u, Title: "新页面"}, nil
}

func (f *fakeBrowserBridge) EvaluateBrowser(_ context.Context, in BrowserEvaluate) (BrowserEvaluateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evalReqs = append(f.evalReqs, in)
	if f.evalErr != nil {
		return BrowserEvaluateResult{}, f.evalErr
	}
	return BrowserEvaluateResult{Value: []byte(`"ok"`), URL: in.ExpectedOrigin + "/", Title: "页面"}, nil
}

var _ BrowserDevices = (*fakeBrowserBridge)(nil)

// seedBrowserDeviceExample 为能力示例准备固定 ID 的设备（platform.browser.device.revoke 示例）。
func (e *testEnv) seedBrowserDeviceExample(t *testing.T, owner uuid.UUID) {
	t.Helper()
	e.exec(t, `INSERT INTO platform.browser_device (id, user_id, name, browser, token_hash, created_at)
VALUES ('0193a5c0-0000-7000-8000-00000000b001', $1, 'Chrome · Windows', 'chrome', '\x00', now())
ON CONFLICT (id) DO UPDATE SET revoked_at = NULL, revoked_by = NULL, user_id = EXCLUDED.user_id`, owner)
	e.exec(t, `DELETE FROM platform.setting WHERE key = $1`, SettingBrowserEnabled)
}

func newBrowserDeviceEnv(t *testing.T, opts ...func(*Deps)) (*testEnv, *fakeBrowserBridge) {
	t.Helper()
	fake := newFakeBrowserBridge()
	e := newTestEnv(t, append([]func(*Deps){func(d *Deps) { d.Browser = fake; d.PublicURL = "https://paas.example.com" }}, opts...)...)
	e.isolateSettings(t, SettingBrowserEnabled, SettingBrowserSiteBlocklist)
	return e, fake
}

func TestBrowserDeviceStoreLifecycle(t *testing.T) {
	e, _ := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("browser_dev"))
	hash := sha256.Sum256([]byte("zbd_token_1"))
	dev, err := e.svc.CreateBrowserDevice(ctx, BrowserDeviceRegistration{UserID: u, Name: "Chrome · Windows", Browser: "chrome", ExtVersion: "0.2.0", TokenHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if dev.UserID != u || dev.Name != "Chrome · Windows" || dev.UserName == "" {
		t.Fatalf("CreateBrowserDevice: %+v", dev)
	}
	got, err := e.svc.LookupBrowserDevice(ctx, hash)
	if err != nil || got.ID != dev.ID {
		t.Fatalf("LookupBrowserDevice: %+v %v", got, err)
	}
	if _, err := e.svc.LookupBrowserDevice(ctx, sha256.Sum256([]byte("other"))); !errors.Is(err, ErrBrowserDeviceNotFound) {
		t.Fatalf("未知令牌应 not found: %v", err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := e.svc.TouchBrowserDevice(ctx, dev.ID, at, "0.2.1"); err != nil {
		t.Fatal(err)
	}
	if v := e.browserQueryOne(t, `SELECT ext_version FROM platform.browser_device WHERE id = $1`, dev.ID); v != "0.2.1" {
		t.Fatalf("ext_version = %q", v)
	}
	// 重新配对替换旧设备。
	dev2, err := e.svc.CreateBrowserDevice(ctx, BrowserDeviceRegistration{UserID: u, Name: "Chrome · Windows", Browser: "chrome", TokenHash: sha256.Sum256([]byte("zbd_token_2")), Replaces: dev.ID})
	if err != nil || dev2.ID == dev.ID {
		t.Fatal(err)
	}
	if _, err := e.svc.LookupBrowserDevice(ctx, hash); !errors.Is(err, ErrBrowserDeviceNotFound) {
		t.Fatalf("被替换的旧设备应失效: %v", err)
	}
	// 90 天未连接视为失效。
	e.exec(t, `UPDATE platform.browser_device SET last_seen_at = now() - interval '91 days', created_at = now() - interval '100 days' WHERE id = $1`, dev2.ID)
	if _, err := e.svc.LookupBrowserDevice(ctx, sha256.Sum256([]byte("zbd_token_2"))); !errors.Is(err, ErrBrowserDeviceNotFound) {
		t.Fatalf("长期未连接应失效: %v", err)
	}
}

func TestBrowserPairStartAndDeviceList(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("browser_pair"))
	p := principal(u)
	out := e.mustBrowserInvoke(t, p, "platform.browser.pair.start", map[string]any{})
	if out["code"] != "ABCD-EFGH" || out["bridgeUrl"] != "wss://paas.example.com/browser/bridge" {
		t.Fatalf("pair.start: %v", out)
	}
	if len(fake.pairUsers) != 1 || fake.pairUsers[0] != u {
		t.Fatalf("StartPairing 用户: %v", fake.pairUsers)
	}
	dev, err := e.svc.CreateBrowserDevice(ctx, BrowserDeviceRegistration{UserID: u, Name: "Edge · macOS", Browser: "edge", ExtVersion: "0.2.0", TokenHash: sha256.Sum256([]byte(uniq("t")))})
	if err != nil {
		t.Fatal(err)
	}
	offline, err := e.svc.CreateBrowserDevice(ctx, BrowserDeviceRegistration{UserID: u, Name: "Chrome · Windows", Browser: "chrome", TokenHash: sha256.Sum256([]byte(uniq("t")))})
	if err != nil {
		t.Fatal(err)
	}
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: u, DeviceID: dev.ID, DeviceName: "Edge · macOS", Browser: "edge", ExtVersion: "0.2.0", ConnectedAt: time.Now()}}
	list := e.mustBrowserInvoke(t, p, "platform.browser.device.list", map[string]any{})
	if list["enabled"] != true || list["available"] != true {
		t.Fatalf("device.list 状态: %v", list)
	}
	devs, _ := list["devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("设备数 = %d: %v", len(devs), list)
	}
	byID := map[string]map[string]any{}
	for _, d := range devs {
		m := d.(map[string]any)
		byID[m["id"].(string)] = m
	}
	if byID[dev.ID.String()]["online"] != true || byID[offline.ID.String()]["online"] != false {
		t.Fatalf("在线状态错误: %v", devs)
	}
	ext, _ := list["extension"].(map[string]any)
	if ext["downloadUrl"] != "/browser/extension.zip" {
		t.Fatalf("extension: %v", ext)
	}
	// 他人看不到。
	other := e.seedUser(t, uniq("browser_pair_other"))
	ol := e.mustBrowserInvoke(t, principal(other), "platform.browser.device.list", map[string]any{})
	if d, _ := ol["devices"].([]any); len(d) != 0 {
		t.Fatalf("他人设备泄露: %v", d)
	}
	// 他人不能移除；本人可以，并断开连接。
	if _, err := e.browserInvoke(t, principal(other), "platform.browser.device.revoke", map[string]any{"deviceId": dev.ID.String()}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("他人移除应 not_found: %v", err)
	}
	r := e.mustBrowserInvoke(t, p, "platform.browser.device.revoke", map[string]any{"deviceId": dev.ID.String()})
	if r["revoked"] != true || len(fake.disconnected) != 1 || fake.disconnected[0] != dev.ID {
		t.Fatalf("revoke: %v %v", r, fake.disconnected)
	}
	if _, err := e.svc.LookupBrowserDevice(ctx, sha256.Sum256([]byte("nope"))); err == nil {
		t.Fatal("应 not found")
	}
	list2 := e.mustBrowserInvoke(t, p, "platform.browser.device.list", map[string]any{})
	if d, _ := list2["devices"].([]any); len(d) != 1 {
		t.Fatalf("移除后设备数 = %d", len(d))
	}
	// 管理员概况：全员设备 + 汇总；管理员可移除他人设备。
	ov := e.mustBrowserInvoke(t, e.admin, "platform.browser.admin.overview", map[string]any{})
	sum, _ := ov["summary"].(map[string]any)
	if ov["enabled"] != true || sum == nil {
		t.Fatalf("admin.overview: %v", ov)
	}
	if _, err := e.browserInvoke(t, e.admin, "platform.browser.device.revoke", map[string]any{"deviceId": offline.ID.String()}); err != nil {
		t.Fatalf("管理员移除他人设备: %v", err)
	}
}

func TestBrowserEnabledSwitch(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	u := e.seedUser(t, uniq("browser_sw"))
	got := e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.get", map[string]any{})
	if got["enabled"] != true {
		t.Fatalf("默认应开启: %v", got)
	}
	set := e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"enabled": false})
	if set["enabled"] != false {
		t.Fatalf("policy.set enabled: %v", set)
	}
	if len(fake.enabledCalls) != 1 || fake.enabledCalls[0] {
		t.Fatalf("应通知桥关闭: %v", fake.enabledCalls)
	}
	if len(fake.appliedPolicies) != 0 {
		t.Fatalf("只改开关不应推送黑名单: %v", fake.appliedPolicies)
	}
	if _, err := e.browserInvoke(t, principal(u), "platform.browser.pair.start", map[string]any{}); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("关闭后 pair.start 应 unavailable: %v", err)
	}
	l := e.mustBrowserInvoke(t, principal(u), "platform.browser.device.list", map[string]any{})
	if l["enabled"] != false {
		t.Fatalf("device.list.enabled: %v", l)
	}
	on, err := e.svc.BrowserEnabled(context.Background())
	if err != nil || on {
		t.Fatalf("BrowserEnabled = %v %v", on, err)
	}
	// 黑名单与开关同时修改。
	e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"enabled": true, "siteBlocklist": []string{"a.example"}})
	if len(fake.appliedPolicies) != 1 || fake.enabledCalls[len(fake.enabledCalls)-1] != true {
		t.Fatalf("同时修改: %v %v", fake.appliedPolicies, fake.enabledCalls)
	}
	// 普通用户不能改开关；settings.update 中只读。
	if RequirementFor("platform.browser.admin.overview") != RequireAdminOrAuditor || RequirementFor("platform.browser.pair.start") != RequireLoggedInNotSystem {
		t.Fatal("授权要求错误")
	}
	if !readOnlySettings[SettingBrowserEnabled] {
		t.Fatal("browser.enabled 应在 settings.update 中只读")
	}
}
