package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// memDevices 是 DeviceStore 的内存实现。
type memDevices struct {
	mu      sync.Mutex
	byHash  map[[32]byte]Device
	touched map[uuid.UUID]time.Time
	removed []uuid.UUID
	created []DeviceRegistration
}

func newMemDevices() *memDevices {
	return &memDevices{byHash: map[[32]byte]Device{}, touched: map[uuid.UUID]time.Time{}}
}

func (m *memDevices) CreateDevice(_ context.Context, reg DeviceRegistration) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if reg.Replaces != uuid.Nil {
		for h, d := range m.byHash {
			if d.ID == reg.Replaces && d.UserID == reg.UserID {
				delete(m.byHash, h)
				m.removed = append(m.removed, d.ID)
			}
		}
	}
	d := Device{ID: uuid.Must(uuid.NewV7()), UserID: reg.UserID, UserName: "张三", Name: reg.Name, Browser: reg.Browser}
	m.byHash[reg.TokenHash] = d
	m.created = append(m.created, reg)
	return d, nil
}

func (m *memDevices) LookupDevice(_ context.Context, hash [32]byte) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.byHash[hash]
	if !ok {
		return Device{}, ErrDeviceNotFound
	}
	return d, nil
}

func (m *memDevices) TouchDevice(_ context.Context, id uuid.UUID, at time.Time, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.touched[id] = at
	return nil
}

func (m *memDevices) revoke(id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, d := range m.byHash {
		if d.ID == id {
			delete(m.byHash, h)
		}
	}
}

func newDeviceEnv(t *testing.T, mutate func(*Options)) (*bridgeEnv, *memDevices) {
	t.Helper()
	devs := newMemDevices()
	env := newBridgeEnv(t, func(o *Options) {
		o.Devices = devs
		if mutate != nil {
			mutate(o)
		}
	})
	return env, devs
}

// pairDevice 完成一次配对：StartPairing → 无 session 连接 → pair → paired → auth_ok → ready。
func (e *bridgeEnv) pairDevice(replaces string) (*testExtension, string, string) {
	e.t.Helper()
	p, err := e.bridge.StartPairing(context.Background(), e.user)
	if err != nil {
		e.t.Fatalf("StartPairing: %v", err)
	}
	if !strings.HasPrefix(p.BridgeURL, "wss://") {
		e.t.Fatalf("BridgeURL = %q", p.BridgeURL)
	}
	ext := e.dial("")
	msg := map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code,
		"device": map[string]any{"name": "Chrome · Windows", "browser": "chrome", "version": "0.2.0"}}
	if replaces != "" {
		msg["replaces"] = replaces
	}
	ext.send(msg)
	paired := ext.expectType("paired", 2*time.Second)
	devID, _ := paired["deviceId"].(string)
	token, _ := paired["deviceToken"].(string)
	if devID == "" || len(token) < 40 || paired["userName"] != "张三" {
		e.t.Fatalf("paired 消息错误: %v", paired)
	}
	ext.expectType("auth_ok", 2*time.Second)
	ext.send(map[string]any{"type": "ready", "protocol": ProtocolVersion, "version": "0.2.0"})
	// 等平台把 ready 处理完（read 循环真正进入 ready 状态）再返回；
	// 设备会话的 ExtVersion 在配对时就有值，不能拿它判断 ready 是否已读，否则关闭时未读入站数据会吞掉 close 帧。
	waitFor(e.t, 2*time.Second, "设备连接就绪", func() bool {
		e.bridge.mu.Lock()
		defer e.bridge.mu.Unlock()
		for _, s := range e.bridge.sessions {
			if s.deviceID.String() == devID && s.conn != nil && s.conn.ready {
				return true
			}
		}
		return false
	})
	return ext, devID, token
}

func TestDevicePairingFlow(t *testing.T) {
	env, devs := newDeviceEnv(t, nil)
	ext, devID, token := env.pairDevice("")

	// 平台只保存令牌哈希。
	devs.mu.Lock()
	reg := devs.created[0]
	devs.mu.Unlock()
	if reg.TokenHash != sha256.Sum256([]byte(token)) || reg.UserID != env.user || reg.Browser != "chrome" || reg.Name != "Chrome · Windows" {
		t.Fatalf("设备登记错误: %+v", reg)
	}
	waitFor(t, 2*time.Second, "设备连接出现在连接列表", func() bool {
		cs := env.bridge.Connections(env.user)
		return len(cs) == 1 && cs[0].DeviceID.String() == devID && cs[0].Browser == "chrome" && cs[0].ExtVersion == "0.2.0"
	})
	if cs := env.bridge.Connections(env.other); len(cs) != 0 {
		t.Fatalf("他人不应看到连接: %+v", cs)
	}
	if all := env.bridge.Connections(uuid.Nil); len(all) != 1 {
		t.Fatalf("全员连接数 = %d", len(all))
	}

	// 断开后用设备令牌重新认证。
	_ = ext.conn.Close()
	waitFor(t, 2*time.Second, "断线后连接消失", func() bool { return len(env.bridge.Connections(env.user)) == 0 })
	ext2 := env.dial("")
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "deviceToken": token, "version": "0.2.0"})
	ext2.expectType("auth_ok", 2*time.Second)
	waitFor(t, 2*time.Second, "重连后在线", func() bool { return len(env.bridge.Connections(env.user)) == 1 })
}

func TestDevicePairingCodeSingleUseAndInvalid(t *testing.T) {
	env, _ := newDeviceEnv(t, nil)
	p, err := env.bridge.StartPairing(context.Background(), env.user)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Code) != 9 || p.Code[4] != '-' {
		t.Fatalf("连接码格式 = %q", p.Code)
	}
	// 新码作废旧码。
	p2, _ := env.bridge.StartPairing(context.Background(), env.user)
	ext := env.dial("")
	ext.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code, "device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	if m := ext.expectType("auth_error", 2*time.Second); !strings.Contains(m["message"].(string), "连接码") {
		t.Fatalf("auth_error: %v", m)
	}
	// 小写与无连字符的输入也能识别。
	ext2 := env.dial("")
	ext2.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": strings.ToLower(strings.ReplaceAll(p2.Code, "-", "")), "device": map[string]any{"name": "x", "browser": "edge", "version": "0.2.0"}})
	ext2.expectType("paired", 2*time.Second)
	// 一次性：再用一次失败。
	ext3 := env.dial("")
	ext3.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p2.Code, "device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	ext3.expectType("auth_error", 2*time.Second)
}

func TestDevicePairingExpired(t *testing.T) {
	env, _ := newDeviceEnv(t, func(o *Options) { o.PairingTTL = 30 * time.Millisecond })
	p, _ := env.bridge.StartPairing(context.Background(), env.user)
	time.Sleep(60 * time.Millisecond)
	ext := env.dial("")
	ext.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code, "device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	ext.expectType("auth_error", 2*time.Second)
}

func TestDeviceRevokedTokenRejectedAndDisconnect(t *testing.T) {
	env, devs := newDeviceEnv(t, nil)
	ext, devID, token := env.pairDevice("")
	id := uuid.MustParse(devID)
	devs.revoke(id)
	if n := env.bridge.DisconnectDevice(id); n != 1 {
		t.Fatalf("DisconnectDevice = %d", n)
	}
	if !ext.expectCloseMessage(2 * time.Second) {
		t.Fatal("被移除的设备应收到 close")
	}
	ext2 := env.dial("")
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "deviceToken": token, "version": "0.2.0"})
	ext2.expectType("auth_error", 2*time.Second)
}

func TestDeviceReplacesOldDevice(t *testing.T) {
	env, devs := newDeviceEnv(t, nil)
	_, devID, _ := env.pairDevice("")
	env.pairDevice(devID)
	devs.mu.Lock()
	defer devs.mu.Unlock()
	if len(devs.removed) != 1 || devs.removed[0].String() != devID {
		t.Fatalf("重新配对应移除旧设备: %v", devs.removed)
	}
}

func TestDeviceDisabledRejectsAndClosesAll(t *testing.T) {
	env, _ := newDeviceEnv(t, nil)
	ext, _, token := env.pairDevice("")
	_, legacy := env.connect()
	// 等两条连接的 ready 都已被处理（否则关闭连接时未读的入站数据会让测试端收不到 close 帧）。
	waitFor(t, 2*time.Second, "两条连接就绪", func() bool {
		cs := env.bridge.Connections(env.user)
		return len(cs) == 2 && cs[0].ExtVersion != "" && cs[1].ExtVersion != ""
	})
	env.bridge.SetEnabled(false)
	if env.bridge.Enabled() {
		t.Fatal("应已关闭")
	}
	if !ext.expectCloseMessage(2 * time.Second) {
		t.Fatal("关闭浏览器连接应断开设备连接")
	}
	if !legacy.expectCloseMessage(2 * time.Second) {
		t.Fatal("关闭浏览器连接应断开临时连接")
	}
	if _, err := env.bridge.StartPairing(context.Background(), env.user); !errors.Is(err, ErrDisabled) {
		t.Fatalf("StartPairing err = %v", err)
	}
	if _, err := env.bridge.StartSession(context.Background(), StartSessionRequest{UserID: env.user}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("StartSession err = %v", err)
	}
	ext2 := env.dial("")
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "deviceToken": token, "version": "0.2.0"})
	if m := ext2.expectType("auth_error", 2*time.Second); !strings.Contains(m["message"].(string), "关闭") {
		t.Fatalf("auth_error: %v", m)
	}
	env.bridge.SetEnabled(true)
	ext3 := env.dial("")
	ext3.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "deviceToken": token, "version": "0.2.0"})
	ext3.expectType("auth_ok", 2*time.Second)
}

func TestDeviceSessionEvaluateAndActiveConnection(t *testing.T) {
	log := &confirmLog{}
	env, _ := newDeviceEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	ext, _, _ := env.pairDevice("")
	conn, ok := env.bridge.ActiveConnection(env.user)
	if !ok {
		t.Fatal("应有在线连接")
	}
	script := "document.title"
	call := startEval(env.bridge, EvaluateRequest{SessionID: conn.SessionID, UserID: env.user, TaskID: "task-1",
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000, Purpose: "读取页面标题"})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "合同管理")
	res, err := call.wait(t, 3*time.Second)
	if err != nil || string(res.Value) != `"合同管理"` {
		t.Fatalf("Evaluate: %v %v", res, err)
	}
	if reqs := log.list(); len(reqs) != 1 || reqs[0].Kind != ConfirmDomainGrant || reqs[0].Purpose != "读取页面标题" || reqs[0].TaskID != "task-1" {
		t.Fatalf("域级授权请求错误: %+v", reqs)
	}

	// 同一任务同站点免确认。
	call2 := startEval(env.bridge, EvaluateRequest{SessionID: conn.SessionID, UserID: env.user, TaskID: "task-1",
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000})
	m2, _ := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha, "x")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(log.list()); n != 1 {
		t.Fatalf("同任务同站点不应再次授权，确认次数 = %d", n)
	}
	// 换任务需重新授权（任务 × 站点）。
	call3 := startEval(env.bridge, EvaluateRequest{SessionID: conn.SessionID, UserID: env.user, TaskID: "task-2",
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000})
	m3, _ := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m3["requestId"], m3["tabId"], testPageURL, sha, "y")
	if _, err := call3.wait(t, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if reqs := log.list(); len(reqs) != 2 || reqs[1].TaskID != "task-2" {
		t.Fatalf("换任务应重新授权: %+v", reqs)
	}
}

func TestGrantTimeoutIndependentOfConfirmTimeout(t *testing.T) {
	var deadline time.Time
	env := newBridgeEnv(t, func(o *Options) {
		o.GrantTimeout = 90 * time.Second
		o.Confirmer = confirmFunc(func(_ context.Context, req ConfirmationRequest) (bool, error) {
			deadline = req.Deadline
			return false, nil
		})
	})
	info, _ := env.connect()
	_, err := env.bridge.Evaluate(context.Background(), EvaluateRequest{SessionID: info.SessionID, UserID: env.user,
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: "1", TimeoutMS: 1000})
	if err == nil {
		t.Fatal("拒绝授权应失败")
	}
	if d := time.Until(deadline); d < 80*time.Second {
		t.Fatalf("域级授权截止时间应约 90 秒，实际剩余 %v", d)
	}
}

func TestPlatformHostAlwaysBlocked(t *testing.T) {
	env := newBridgeEnv(t, func(o *Options) {
		o.PlatformHost = "paas.corp.example"
		o.Confirmer = allowDomainConfirmer(&confirmLog{}, nil)
	})
	info := env.startSession("")
	ext := env.dial(info.SessionID)
	ok := ext.auth(info.Token)
	raw, _ := json.Marshal(ok["blockedHosts"])
	if !strings.Contains(string(raw), "paas.corp.example") {
		t.Fatalf("auth_ok.blockedHosts 应含平台主机: %s", raw)
	}
	_, err := env.bridge.Evaluate(context.Background(), EvaluateRequest{SessionID: info.SessionID, UserID: env.user,
		TabID: testTabID, ExpectedOrigin: "https://paas.corp.example", Script: "1", TimeoutMS: 1000})
	var be *Error
	if !errors.As(err, &be) || be.Code != CodeSiteForbidden {
		t.Fatalf("平台自身页面应被禁止: %v", err)
	}
	// 策略更新后仍包含平台主机。
	if err := env.bridge.ApplyPolicy(context.Background(), []string{"a.example"}); err != nil {
		t.Fatal(err)
	}
	pm := ext.expectType("policy", 2*time.Second)
	raw, _ = json.Marshal(pm["blockedHosts"])
	if !strings.Contains(string(raw), "paas.corp.example") || !strings.Contains(string(raw), "a.example") {
		t.Fatalf("policy.blockedHosts: %s", raw)
	}
}

// ADR-192：脚本结束后保护期内的残留请求仍须逐次确认，并写独立审计。
func TestGuardResidualRequestIsConfirmedAndAudited(t *testing.T) {
	log := &confirmLog{}
	decide := make(chan bool, 4)
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = allowDomainConfirmer(log, func(_ context.Context, req ConfirmationRequest) (bool, error) {
			return <-decide, nil
		})
	})
	info, ext := env.connect()
	script := "setTimeout(() => fetch('/transfer', {method:'POST'}), 3000); 1"
	call := startEval(env.bridge, EvaluateRequest{SessionID: info.SessionID, UserID: env.user, RequestID: "r-late",
		TaskID: "task-9", TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000, Purpose: "查询订单"})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, 1)
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	// 脚本已结束：延迟发出的 POST 仍被扩展拦截并请求确认。
	decide <- false
	ext.send(map[string]any{"type": "confirm_request", "approvalId": "r-late|g1", "requestId": "r-late", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/transfer", "resourceType": "Fetch", "scriptSha256": sha, "at": time.Now().UnixMilli()})
	cr := ext.expectType("confirm_result", 3*time.Second)
	if cr["approvalId"] != "r-late|g1" || cr["allow"] != false {
		t.Fatalf("残留请求被拒应 allow=false: %v", cr)
	}
	decide <- true
	ext.send(map[string]any{"type": "confirm_request", "approvalId": "r-late|g2", "requestId": "r-late", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/save", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli()})
	cr2 := ext.expectType("confirm_result", 3*time.Second)
	if cr2["allow"] != true {
		t.Fatalf("员工允许后应 allow=true: %v", cr2)
	}
	reqs := log.list()
	var residual []ConfirmationRequest
	for _, r := range reqs {
		if r.Kind == ConfirmNetworkRequest {
			residual = append(residual, r)
		}
	}
	if len(residual) != 2 || !residual[0].AfterScript || residual[0].Script != script || residual[0].TaskID != "task-9" || residual[0].Purpose != "查询订单" {
		t.Fatalf("残留请求确认上下文错误: %+v", residual)
	}
	recs := env.audit.waitFor(t, 2*time.Second, func(rs []AuditRecord) bool {
		n := 0
		for _, r := range rs {
			if r.Action == "guard_request" {
				n++
			}
		}
		return n == 2
	})
	for _, r := range recs {
		if r.Action != "guard_request" {
			continue
		}
		if r.Kind != AuditKindAction || r.Script != script || r.ScriptSHA256 != sha || len(r.Confirmations) != 1 || r.TaskID != "task-9" {
			t.Fatalf("残留请求审计错误: %+v", r)
		}
	}
	// 其他标签页引用该 requestId 仍是协议违规。
	ext.send(map[string]any{"type": "confirm_request", "approvalId": "r-late|g3", "requestId": "r-late", "tabId": testTabID + 1,
		"method": "POST", "url": testOrigin + "/x", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli()})
	ext.expectClosed(2 * time.Second)
}

func TestGuardClearedOnReconnect(t *testing.T) {
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(&confirmLog{}, nil) })
	info, ext := env.connect()
	script := "1"
	call := startEval(env.bridge, EvaluateRequest{SessionID: info.SessionID, UserID: env.user, RequestID: "r-g",
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, 1)
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	_ = ext.conn.Close()
	waitFor(t, 2*time.Second, "断线", func() bool { _, c, _ := env.bridge.sessionProbe(info.SessionID); return !c })
	ext2 := env.dial(info.SessionID)
	ext2.auth(info.Token)
	ext2.send(map[string]any{"type": "confirm_request", "approvalId": "r-g|1", "requestId": "r-g", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/x", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli()})
	ext2.expectClosed(2 * time.Second)
}

func TestListTabsAndOpenTab(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	type tabsOut struct {
		tabs []TabInfo
		err  error
	}
	ch := make(chan tabsOut, 1)
	go func() {
		tabs, err := env.bridge.ListTabs(context.Background(), env.user, info.SessionID)
		ch <- tabsOut{tabs, err}
	}()
	m := ext.expectType("listTabs", 2*time.Second)
	ext.send(map[string]any{"type": "tabsResult", "requestId": m["requestId"], "ok": true, "tabs": []any{
		map[string]any{"tabId": 3, "url": testPageURL, "title": "CRM", "active": true},
		map[string]any{"tabId": 4, "url": "https://www.bank.example/home", "title": "银行"},
	}})
	out := <-ch
	if out.err != nil || len(out.tabs) != 1 || out.tabs[0].TabID != 3 || !out.tabs[0].Active {
		t.Fatalf("ListTabs 应过滤黑名单: %+v %v", out.tabs, out.err)
	}

	type openOut struct {
		tab TabInfo
		err error
	}
	och := make(chan openOut, 1)
	go func() {
		tab, err := env.bridge.OpenTab(context.Background(), OpenTabRequest{UserID: env.user, SessionID: info.SessionID, URL: "https://crm.example.com/list", TaskID: "task-1"})
		och <- openOut{tab, err}
	}()
	om := ext.expectType("openTab", 2*time.Second)
	if om["url"] != "https://crm.example.com/list" {
		t.Fatalf("openTab.url = %v", om["url"])
	}
	ext.send(map[string]any{"type": "tabOpened", "requestId": om["requestId"], "ok": true, "tab": map[string]any{"tabId": 9, "url": "https://crm.example.com/list", "title": "列表"}})
	oo := <-och
	if oo.err != nil || oo.tab.TabID != 9 {
		t.Fatalf("OpenTab: %+v %v", oo.tab, oo.err)
	}
	env.audit.waitFor(t, 2*time.Second, func(rs []AuditRecord) bool {
		for _, r := range rs {
			if r.Action == "open_tab" && r.URL == "https://crm.example.com/list" && r.TaskID == "task-1" {
				return true
			}
		}
		return false
	})
	// 黑名单网址不下发。
	if _, err := env.bridge.OpenTab(context.Background(), OpenTabRequest{UserID: env.user, SessionID: info.SessionID, URL: "https://x.bank.example/"}); err == nil {
		t.Fatal("黑名单网址应被拒绝")
	}
	if _, err := env.bridge.OpenTab(context.Background(), OpenTabRequest{UserID: env.user, SessionID: info.SessionID, URL: "file:///etc/passwd"}); err == nil {
		t.Fatal("file:// 应被拒绝")
	}
	// 扩展报错。
	go func() {
		_, err := env.bridge.ListTabs(context.Background(), env.user, info.SessionID)
		ch <- tabsOut{nil, err}
	}()
	m = ext.expectType("listTabs", 2*time.Second)
	ext.send(map[string]any{"type": "error", "requestId": m["requestId"], "code": "internal_error", "message": "坏了"})
	if out := <-ch; out.err == nil {
		t.Fatal("扩展错误应返回错误")
	}
	// 他人不能使用会话。
	if _, err := env.bridge.ListTabs(context.Background(), env.other, info.SessionID); err == nil {
		t.Fatal("非会话所有者应被拒绝")
	}
}

// 越权修复（ADR-523）：配对时 replaces 指向他人的设备，不能断开他人设备的连接。
func TestDeviceReplacesOtherUsersDeviceKeepsIt(t *testing.T) {
	env, _ := newDeviceEnv(t, nil)
	_, devID, _ := env.pairDevice("")
	p, err := env.bridge.StartPairing(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	ext := env.dial("")
	ext.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code, "replaces": devID,
		"device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	ext.expectType("paired", 2*time.Second)
	if n := env.bridge.DisconnectDevice(uuid.MustParse(devID)); n != 1 {
		t.Fatalf("他人设备的连接应保留：DisconnectDevice = %d", n)
	}
}
