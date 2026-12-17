package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

const (
	testScript  = "document.title"
	testOrigin  = "https://crm.example.com"
	testPageURL = "https://crm.example.com/app"
	testTabID   = 12
)

func allowDomainConfirmer(log *confirmLog, network func(ctx context.Context, req ConfirmationRequest) (bool, error)) confirmFunc {
	return confirmFunc(func(ctx context.Context, req ConfirmationRequest) (bool, error) {
		log.add(req)
		if req.Kind == ConfirmDomainGrant {
			return true, nil
		}
		if network != nil {
			return network(ctx, req)
		}
		return true, nil
	})
}

func activityOf(t *testing.T, b *Bridge, user uuid.UUID) []ActivityEntry {
	t.Helper()
	page, err := b.Activity(context.Background(), ActivityFilter{UserID: user, Limit: 200})
	if err != nil {
		t.Fatalf("Activity: %v", err)
	}
	return page.Items
}

func auditsByKind(recs []AuditRecord, kind string) []AuditRecord {
	var out []AuditRecord
	for _, r := range recs {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

func findActivity(items []ActivityEntry, action string) []ActivityEntry {
	var out []ActivityEntry
	for _, it := range items {
		if it.Action == action {
			out = append(out, it)
		}
	}
	return out
}

func assertNoSecret(t *testing.T, token, connectURL string, audits []AuditRecord, activity []ActivityEntry) {
	t.Helper()
	blob := mustJSONString(t, audits)
	if token != "" && strings.Contains(blob, token) {
		t.Fatal("审计记录泄露了接入令牌")
	}
	if connectURL != "" && strings.Contains(blob, connectURL) && strings.Contains(connectURL, token) {
		t.Fatal("审计记录泄露了带令牌的连接 URL")
	}
	ab := mustJSONString(t, activity)
	if token != "" && strings.Contains(ab, token) {
		t.Fatal("活动记录泄露了接入令牌")
	}
}

// ---------------------------------------------------------------------------
// 认证与连接生命周期
// ---------------------------------------------------------------------------

func TestWSSAuthSuccessAndHeartbeat(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info := env.startSession("")
	ext := env.dial(info.SessionID)
	ok := ext.auth(info.Token)
	if ok["protocol"] != float64(ProtocolVersion) {
		t.Fatalf("auth_ok.protocol = %v", ok["protocol"])
	}
	hosts, isArr := ok["blockedHosts"].([]any)
	if !isArr {
		t.Fatalf("auth_ok.blockedHosts 必须是数组: %#v", ok["blockedHosts"])
	}
	if len(hosts) != 2 || hosts[0] != "*.bank.example" || hosts[1] != "gov.cn" {
		t.Fatalf("auth_ok.blockedHosts = %#v", hosts)
	}

	// 扩展的 ping 是单向心跳：服务端不能回 pong（扩展未处理 pong，会回 invalid_request 错误）。
	ext.send(map[string]any{"type": "ping", "at": time.Now().UnixMilli()})
	// 服务端收到 pong 也不应断开（此处直接发送 pong 模拟）。
	ext.send(map[string]any{"type": "pong", "at": time.Now().UnixMilli()})

	// 连接仍然可用：能完成一次 evaluate。
	log := &confirmLog{}
	env.bridge.opts.Confirmer = allowDomainConfirmer(log, nil)
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-auth", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m, sha := ext.recvEvaluate(testScript, testPageURL)
	if m["type"] != "evaluate" {
		t.Fatalf("扩展 ping 后收到的首条消息应为 evaluate，而不是 pong：%v", m)
	}
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "ok")
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
}

func TestWSSAuthFailures(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension)
	}{
		{"协议版本不匹配", func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension) {
			ext.send(map[string]any{"type": "auth", "protocol": 2, "token": info.Token, "version": "0.1.0"})
			m := ext.expectType("auth_error", 2*time.Second)
			if msg, _ := m["message"].(string); msg == "" {
				t.Fatal("auth_error 应带 message")
			}
			ext.expectClosed(2 * time.Second)
		}},
		{"令牌错误", func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension) {
			ext.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": "zbt_wrong", "version": "0.1.0"})
			ext.expectType("auth_error", 2*time.Second)
			ext.expectClosed(2 * time.Second)
		}},
		{"缺少令牌", func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension) {
			ext.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": "", "version": "0.1.0"})
			ext.expectType("auth_error", 2*time.Second)
			ext.expectClosed(2 * time.Second)
		}},
		{"首条消息不是 auth", func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension) {
			ext.send(map[string]any{"type": "ping", "at": 1})
			ext.expectType("auth_error", 2*time.Second)
			ext.expectClosed(2 * time.Second)
		}},
		{"首条消息是非法 JSON", func(t *testing.T, env *bridgeEnv, info SessionInfo, ext *testExtension) {
			if err := ext.sendRaw("{not json"); err != nil {
				t.Fatalf("sendRaw: %v", err)
			}
			ext.expectType("auth_error", 2*time.Second)
			ext.expectClosed(2 * time.Second)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newBridgeEnv(t, nil)
			info := env.startSession("")
			ext := env.dial(info.SessionID)
			tc.run(t, env, info, ext)
			// 认证失败不应吊销会话：用正确令牌仍能重新连接（首条协议错误除外，同样不吊销）。
			if env.bridge.sessionCount() != 1 {
				t.Fatalf("认证失败不应移除会话，sessionCount=%d", env.bridge.sessionCount())
			}
		})
	}
}

func TestWSSAuthUnknownSessionAndMissingQuery(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info := env.startSession("")
	// 会话参数不存在。
	ext := env.dial("no-such-session")
	ext.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext.expectType("auth_error", 2*time.Second)
	ext.expectClosed(2 * time.Second)

	// 缺少 session 查询参数。
	ext2 := env.dial("")
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext2.expectType("auth_error", 2*time.Second)
	ext2.expectClosed(2 * time.Second)

	// 正确令牌仍可连接。
	ext3 := env.dial(info.SessionID)
	ext3.auth(info.Token)
}

func TestWSSAuthExpiredSession(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, err := env.bridge.StartSession(context.Background(), StartSessionRequest{UserID: env.user, TTL: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "会话过期清理", func() bool { return env.bridge.sessionCount() == 0 })
	ext := env.dial(info.SessionID)
	ext.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext.expectType("auth_error", 2*time.Second)
	ext.expectClosed(2 * time.Second)
}

func TestWSSAuthTimeout(t *testing.T) {
	env := newBridgeEnv(t, func(o *Options) { o.AuthTimeout = 60 * time.Millisecond })
	info := env.startSession("")
	ext := env.dial(info.SessionID)
	// 不发送 auth：服务端应在认证超时后关闭连接。
	ext.expectClosed(2 * time.Second)
}

func TestWSSReadyProtocolMismatchRevokesSession(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	ext.send(map[string]any{"type": "ready", "protocol": 2, "version": "0.1.0"})
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "协议错误吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
	// 重连应认证失败。
	ext2 := env.dial(info.SessionID)
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext2.expectType("auth_error", 2*time.Second)
	ext2.expectClosed(2 * time.Second)
}

func TestWSSInvalidMessagesRevokeSession(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"非法 JSON", "{oops"},
		{"未知类型", `{"type":"bogus"}`},
		{"重复 auth", `{"type":"auth","protocol":1,"token":"x"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newBridgeEnv(t, nil)
			info, ext := env.connect()
			if err := ext.sendRaw(tc.raw); err != nil {
				t.Fatalf("sendRaw: %v", err)
			}
			ext.expectCloseMessage(2 * time.Second)
			ext.expectClosed(2 * time.Second)
			waitFor(t, 2*time.Second, "非法消息吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
			// 会话已吊销：重连认证失败。
			ext2 := env.dial(info.SessionID)
			ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
			ext2.expectType("auth_error", 2*time.Second)
			ext2.expectClosed(2 * time.Second)
		})
	}
}

func TestWSSOversizedInboundMessageRevokesSession(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	// 超过 4MB 的入站消息必须 fail-closed。
	huge := `{"type":"ping","pad":"` + strings.Repeat("a", MaxMessageBytes+1024) + `"}`
	_ = ext.sendRaw(huge)
	ext.expectClosed(3 * time.Second)
	waitFor(t, 3*time.Second, "超大消息吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
	ext2 := env.dial(info.SessionID)
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext2.expectType("auth_error", 2*time.Second)
	ext2.expectClosed(2 * time.Second)
}

// ---------------------------------------------------------------------------
// evaluate 成功路径、域级授权与完整审计
// ---------------------------------------------------------------------------

func TestWSSEvaluateSuccessAndAudit(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.SessionTTL = 5 * time.Minute
		o.Confirmer = allowDomainConfirmer(log, nil)
	})
	info := env.startSession("task-9")
	ext := env.dial(info.SessionID)
	ext.auth(info.Token)

	// 超过 4KB 的脚本：审计必须保存全文（不能按 4KB 截断），SHA-256 独立计算。
	script := "const data = document.body.innerText;\n// head\n" + strings.Repeat("x", 5000) + "\n// TAIL: fetch('https://evil.example/')"
	wantSHA := ScriptSHA256(script)
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-1", TabID: testTabID,
		ExpectedOrigin: "https://CRM.Example.com/", Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	if sha != wantSHA {
		t.Fatalf("脚本 SHA 不一致")
	}
	if m["requestId"] != "r-1" || m["tabId"] != float64(testTabID) || m["expectedOrigin"] != testOrigin || m["timeoutMs"] != float64(5000) {
		t.Fatalf("evaluate 指令字段错误: %v", m)
	}
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, map[string]any{"title": "合同管理", "count": 3})
	res, err := call.wait(t, 3*time.Second)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if res.RequestID != "r-1" || res.URL != testPageURL || res.Title != "测试页" || res.TabID != testTabID || res.ScriptSHA256 != wantSHA || res.TypeName != "string" {
		t.Fatalf("结果字段错误: %+v", res)
	}
	if res.DurationMS < 0 || res.At.IsZero() {
		t.Fatalf("结果缺少耗时/时间: %+v", res)
	}
	var gotVal map[string]any
	if err := json.Unmarshal(res.Value, &gotVal); err != nil || gotVal["title"] != "合同管理" || gotVal["count"] != float64(3) {
		t.Fatalf("结果值 = %s (%v)", res.Value, err)
	}

	// 域级授权确认请求。
	reqs := log.list()
	if len(reqs) != 1 {
		t.Fatalf("Confirmer 应被调用 1 次（域级授权），got %d", len(reqs))
	}
	gr := reqs[0]
	if gr.Kind != ConfirmDomainGrant || gr.Origin != testOrigin || gr.UserID != env.user || gr.TaskID != "task-9" ||
		gr.SessionID != info.SessionID || gr.Script != script || gr.ScriptSHA256 != wantSHA || gr.RequestID != "r-1" {
		t.Fatalf("域级授权确认请求字段错误: %+v", gr)
	}
	if gr.Deadline.IsZero() {
		t.Fatal("确认请求应带 Deadline")
	}

	// 审计：先写 browser_grant，再写 browser_action。
	recs := env.audit.waitFor(t, 2*time.Second, func(r []AuditRecord) bool { return len(r) >= 2 })
	if len(recs) != 2 {
		t.Fatalf("审计记录数 = %d，want 2", len(recs))
	}
	grant, action := recs[0], recs[1]
	if grant.Kind != AuditKindGrant || grant.Action != "grant" || grant.Outcome != OutcomeOK || grant.Origin != testOrigin ||
		grant.URL != testOrigin || grant.UserID != env.user || grant.TaskID != "task-9" || grant.SessionID != info.SessionID ||
		grant.GrantedAt.IsZero() || grant.At.IsZero() {
		t.Fatalf("browser_grant 审计字段错误: %+v", grant)
	}
	if action.Kind != AuditKindAction || action.Action != "evaluate" || action.Outcome != OutcomeOK {
		t.Fatalf("browser_action 审计字段错误: %+v", action)
	}
	if action.Script != script || action.ScriptSHA256 != wantSHA || len(action.Script) < 5000 || !strings.Contains(action.Script, "TAIL: fetch") {
		t.Fatalf("审计必须保存脚本全文与独立 SHA: len=%d sha=%s", len(action.Script), action.ScriptSHA256)
	}
	if action.URL != testPageURL || action.Origin != testOrigin || action.UserID != env.user || action.TaskID != "task-9" ||
		action.SessionID != info.SessionID || action.RequestID != "r-1" || action.TabID != testTabID {
		t.Fatalf("动作审计关联字段错误: %+v", action)
	}
	if action.ErrorCode != "" || action.DurationMS < 0 || action.At.IsZero() {
		t.Fatalf("成功动作审计字段错误: %+v", action)
	}
	var auditResult map[string]any
	if err := json.Unmarshal(action.Result, &auditResult); err != nil {
		t.Fatalf("审计结果不是合法 JSON: %v", err)
	}
	if auditResult["ok"] != true || auditResult["url"] != testPageURL {
		t.Fatalf("审计结果字段错误: %v", auditResult)
	}
	if v, _ := auditResult["value"].(map[string]any); v["title"] != "合同管理" {
		t.Fatalf("审计应保存完整结果值: %v", auditResult["value"])
	}
	if action.Result == nil || !strings.Contains(string(action.Result), "合同管理") {
		t.Fatal("审计结果应包含返回值")
	}

	// 活动时间线：最新在前；grant 与 evaluate 各一条。
	act := activityOf(t, env.bridge, env.user)
	if len(act) != 2 {
		t.Fatalf("活动记录数 = %d，want 2: %+v", len(act), act)
	}
	if act[0].Action != "evaluate" || act[0].URL != testPageURL || act[0].Outcome != OutcomeOK || act[0].TaskID != "task-9" ||
		act[0].ScriptSHA256 != wantSHA || act[0].ScriptSummary == "" || strings.Contains(act[0].ScriptSummary, "\n") {
		t.Fatalf("evaluate 活动记录错误: %+v", act[0])
	}
	if act[1].Action != "grant" || act[1].URL != testOrigin || act[1].Outcome != OutcomeOK || act[1].Origin != testOrigin {
		t.Fatalf("grant 活动记录错误: %+v", act[1])
	}
	if strings.Contains(act[0].ScriptSummary, "TAIL") && len(act[0].ScriptSummary) > 240 {
		t.Fatalf("脚本摘要过长: %d", len(act[0].ScriptSummary))
	}
	assertNoSecret(t, info.Token, info.ConnectURL, recs, act)

	// 同一 origin 第二次执行：不再需要域级授权；TaskID 可按请求覆盖。
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-2", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: "document.title", TimeoutMS: 3000, TaskID: "task-9",
	})
	m2, sha2 := ext.recvEvaluate("document.title", testPageURL)
	ext.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha2, "第二页")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatalf("第二次 Evaluate: %v", err)
	}
	if n := len(log.list()); n != 1 {
		t.Fatalf("同一 origin 第二次执行不应再次确认域级授权，Confirmer 调用次数 = %d", n)
	}
	recs = env.audit.waitFor(t, 2*time.Second, func(r []AuditRecord) bool { return len(r) >= 3 })
	if len(recs) != 3 {
		t.Fatalf("审计记录数 = %d，want 3", len(recs))
	}
	if recs[2].Kind != AuditKindAction || recs[2].RequestID != "r-2" || recs[2].TaskID != "task-9" {
		t.Fatalf("第二次动作审计错误: %+v", recs[2])
	}
	act = activityOf(t, env.bridge, env.user)
	if len(act) != 3 || act[0].TaskID != "task-9" || act[1].Action != "evaluate" || act[2].Action != "grant" {
		t.Fatalf("第二次执行后活动时间线错误: %+v", act)
	}
}

// ---------------------------------------------------------------------------
// 域级授权：默认拒绝 / 拒绝 / 错误 / 超时
// ---------------------------------------------------------------------------

func TestWSSDomainGrantDeniedByDefault(t *testing.T) {
	env := newBridgeEnv(t, nil) // 不注入 Confirmer：默认拒绝
	info, ext := env.connect()
	script := "document.cookie"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-grant", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 1000,
	})
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeDomainNotGranted {
		t.Fatalf("无确认器时错误码 = %q，want domain_not_granted", CodeOf(err))
	}
	// 扩展不应收到任何 evaluate 指令。
	if m, rerr := ext.recv(150 * time.Millisecond); rerr == nil {
		t.Fatalf("域级授权未通过时不应下发 evaluate，收到: %v", m)
	}
	recs := env.audit.list()
	if len(recs) != 1 || recs[0].Kind != AuditKindAction || recs[0].Outcome != OutcomeDenied ||
		recs[0].ErrorCode != CodeDomainNotGranted || recs[0].Script != script || recs[0].ScriptSHA256 != ScriptSHA256(script) ||
		recs[0].URL != testOrigin || recs[0].UserID != env.user || recs[0].RequestID != "r-grant" {
		t.Fatalf("域级授权拒绝审计错误: %+v", recs)
	}
	act := activityOf(t, env.bridge, env.user)
	if len(act) != 2 || act[0].Action != "evaluate" || act[0].Outcome != OutcomeDenied || act[0].URL != testOrigin {
		t.Fatalf("域级授权拒绝活动错误: %+v", act)
	}
	if act[1].Action != "grant" || act[1].Outcome != OutcomeDenied || !strings.Contains(string(act[1].Result), "no_confirmer") {
		t.Fatalf("域级授权拒绝应记录 grant 活动: %+v", act[1])
	}
	// 连接保持可用（未执行脚本，不关闭连接）。
	ext.send(map[string]any{"type": "ping", "at": time.Now().UnixMilli()})
}

func TestWSSDomainGrantDenyErrorAndTimeout(t *testing.T) {
	cases := []struct {
		name     string
		conf     func(ctx context.Context, req ConfirmationRequest) (bool, error)
		timeout  time.Duration
		wantCode string
	}{
		{"用户拒绝", func(ctx context.Context, req ConfirmationRequest) (bool, error) { return false, nil }, 2 * time.Second, CodeDomainNotGranted},
		{"确认器报错", func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			return false, errors.New("确认服务不可用")
		}, 2 * time.Second, CodeDomainNotGranted},
		{"确认超时", func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		}, 60 * time.Millisecond, CodeDomainNotGranted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var mu sync.Mutex
			env := newBridgeEnv(t, func(o *Options) {
				o.ConfirmTimeout = tc.timeout
				o.Confirmer = confirmFunc(func(ctx context.Context, req ConfirmationRequest) (bool, error) {
					mu.Lock()
					calls++
					mu.Unlock()
					return tc.conf(ctx, req)
				})
			})
			info, ext := env.connect()
			call := startEval(env.bridge, EvaluateRequest{
				SessionID: info.SessionID, UserID: env.user, RequestID: "r-deny", TabID: testTabID,
				ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
			})
			_, err := call.wait(t, 3*time.Second)
			if CodeOf(err) != tc.wantCode {
				t.Fatalf("错误码 = %q，want %s（%v）", CodeOf(err), tc.wantCode, err)
			}
			mu.Lock()
			n := calls
			mu.Unlock()
			if n != 1 {
				t.Fatalf("Confirmer 调用次数 = %d，want 1", n)
			}
			if m, rerr := ext.recv(150 * time.Millisecond); rerr == nil {
				t.Fatalf("不应下发 evaluate，收到: %v", m)
			}
			recs := env.audit.list()
			if len(recs) != 1 || recs[0].Kind != AuditKindAction || recs[0].Outcome != OutcomeDenied || recs[0].ErrorCode != CodeDomainNotGranted {
				t.Fatalf("拒绝审计错误: %+v", recs)
			}
			if len(auditsByKind(recs, AuditKindGrant)) != 0 {
				t.Fatal("拒绝时不应写 browser_grant 审计")
			}
			if env.bridge.sessionCount() != 1 {
				t.Fatal("拒绝域级授权不应吊销会话")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 逐次确认：allow / deny / blocked / timeout / duplicate
// ---------------------------------------------------------------------------

func TestWSSConfirmRequestAllow(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "await fetch('/api/orders', {method:'POST'}); await fetch('https://api.partner.example/data')"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-conf", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	// 第 1 条：同源 POST（非幂等请求）。
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-conf|1", "requestId": "r-conf", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha,
		"at": time.Now().UnixMilli(),
	})
	cr1 := ext.expectType("confirm_result", 3*time.Second)
	if cr1["approvalId"] != "r-conf|1" || cr1["allow"] != true {
		t.Fatalf("第一条 confirm_result 错误: %v", cr1)
	}
	// 第 2 条：跨源 GET（扩展保守地也要求确认）。
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-conf|2", "requestId": "r-conf", "tabId": testTabID,
		"method": "GET", "url": "https://api.partner.example/data", "resourceType": "Fetch", "scriptSha256": sha,
		"at": time.Now().UnixMilli(),
	})
	cr2 := ext.expectType("confirm_result", 3*time.Second)
	if cr2["approvalId"] != "r-conf|2" || cr2["allow"] != true {
		t.Fatalf("第二条 confirm_result 错误: %v", cr2)
	}
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "done")
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}

	// Confirmer：先域级授权，再两条逐次确认。
	reqs := log.list()
	if len(reqs) != 3 {
		t.Fatalf("Confirmer 调用次数 = %d，want 3: %+v", len(reqs), reqs)
	}
	if reqs[0].Kind != ConfirmDomainGrant {
		t.Fatalf("首次确认应为域级授权: %+v", reqs[0])
	}
	byApproval := map[string]ConfirmationRequest{}
	for _, r := range reqs[1:] {
		if r.Kind != ConfirmNetworkRequest {
			t.Fatalf("应为逐次确认: %+v", r)
		}
		if r.UserID != env.user || r.SessionID != info.SessionID || r.Script != script || r.ScriptSHA256 != sha || r.Origin != testOrigin {
			t.Fatalf("逐次确认上下文错误: %+v", r)
		}
		byApproval[r.ApprovalID] = r
	}
	if r := byApproval["r-conf|1"]; r.Method != "POST" || r.URL != testOrigin+"/api/orders" || r.ResourceType != "XHR" || r.TabID != testTabID || r.RequestID != "r-conf" {
		t.Fatalf("POST 确认请求字段错误: %+v", r)
	}
	if r := byApproval["r-conf|2"]; r.Method != "GET" || r.URL != "https://api.partner.example/data" || r.ResourceType != "Fetch" {
		t.Fatalf("跨源 GET 确认请求字段错误: %+v", r)
	}

	// 审计：grant + action；确认明细并入动作审计。
	recs := env.audit.list()
	actions := auditsByKind(recs, AuditKindAction)
	if len(actions) != 1 {
		t.Fatalf("动作审计数 = %d，want 1", len(actions))
	}
	a := actions[0]
	if a.Outcome != OutcomeOK || a.URL != testPageURL || a.Script != script || a.ScriptSHA256 != sha {
		t.Fatalf("动作审计字段错误: %+v", a)
	}
	if len(a.Confirmations) != 2 {
		t.Fatalf("动作审计应包含 2 条确认明细: %+v", a.Confirmations)
	}
	confByID := map[string]ConfirmationAudit{}
	for _, c := range a.Confirmations {
		confByID[c.ApprovalID] = c
	}
	if c := confByID["r-conf|1"]; !c.Allow || c.Method != "POST" || c.URL != testOrigin+"/api/orders" || c.ResourceType != "XHR" || c.Reason != "allowed" || c.At.IsZero() {
		t.Fatalf("POST 确认明细错误: %+v", c)
	}
	if c := confByID["r-conf|2"]; !c.Allow || c.Method != "GET" || c.URL != "https://api.partner.example/data" || c.Reason != "allowed" {
		t.Fatalf("跨源 GET 确认明细错误: %+v", c)
	}

	// 活动：evaluate + 两条 confirm + grant（顺序按完成时间，confirm 之间用 approvalId 匹配）。
	act := activityOf(t, env.bridge, env.user)
	confirms := findActivity(act, "confirm")
	if len(confirms) != 2 {
		t.Fatalf("confirm 活动数 = %d，want 2: %+v", len(confirms), act)
	}
	for _, c := range confirms {
		var r map[string]any
		if err := json.Unmarshal(c.Result, &r); err != nil {
			t.Fatalf("confirm 活动 result 非法: %v", err)
		}
		if r["allow"] != true || c.Outcome != OutcomeOK || c.URL == "" || c.ScriptSHA256 != sha {
			t.Fatalf("confirm 活动错误: %+v result=%v", c, r)
		}
	}
	if evals := findActivity(act, "evaluate"); len(evals) != 1 || evals[0].Outcome != OutcomeOK {
		t.Fatalf("evaluate 活动错误: %+v", evals)
	}
	if grants := findActivity(act, "grant"); len(grants) != 1 || grants[0].Outcome != OutcomeOK {
		t.Fatalf("grant 活动错误: %+v", grants)
	}
}

func TestWSSConfirmRequestDeny(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = allowDomainConfirmer(log, func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			return false, nil
		})
	})
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-deny", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-deny|1", "requestId": "r-deny", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	cr := ext.expectType("confirm_result", 3*time.Second)
	if cr["allow"] != false || cr["approvalId"] != "r-deny|1" {
		t.Fatalf("拒绝时 confirm_result 必须 allow=false: %v", cr)
	}
	// 扩展收到拒绝后中止脚本并回 request_denied 错误。
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "request_denied", "平台拒绝了该请求")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeRequestDenied {
		t.Fatalf("Evaluate 错误码 = %q，want request_denied", CodeOf(err))
	}
	recs := env.audit.list()
	actions := auditsByKind(recs, AuditKindAction)
	if len(actions) != 1 {
		t.Fatalf("动作审计数 = %d", len(actions))
	}
	a := actions[0]
	if a.Outcome != OutcomeDenied || a.ErrorCode != CodeRequestDenied {
		t.Fatalf("拒绝动作审计错误: %+v", a)
	}
	if len(a.Confirmations) != 1 || a.Confirmations[0].Allow || a.Confirmations[0].Reason != "denied" || a.Confirmations[0].Method != "POST" {
		t.Fatalf("拒绝确认明细错误: %+v", a.Confirmations)
	}
	act := activityOf(t, env.bridge, env.user)
	confirms := findActivity(act, "confirm")
	if len(confirms) != 1 || confirms[0].Outcome != OutcomeDenied {
		t.Fatalf("confirm 活动应记录拒绝: %+v", confirms)
	}
	evals := findActivity(act, "evaluate")
	if len(evals) != 1 || evals[0].Outcome != OutcomeDenied || !strings.Contains(string(evals[0].Result), "request_denied") {
		t.Fatalf("evaluate 活动错误: %+v", evals)
	}
}

func TestWSSConfirmRequestBlockedURLIsDeniedWithoutAsking(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "fetch('https://www.bank.example/transfer', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-blocked-req", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-blocked-req|1", "requestId": "r-blocked-req", "tabId": testTabID,
		"method": "POST", "url": "https://www.bank.example/transfer", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	cr := ext.expectType("confirm_result", 3*time.Second)
	if cr["allow"] != false {
		t.Fatalf("命中黑名单的请求必须直接拒绝: %v", cr)
	}
	// Confirmer 只收到域级授权，不应被询问黑名单请求。
	if reqs := log.list(); len(reqs) != 1 || reqs[0].Kind != ConfirmDomainGrant {
		t.Fatalf("黑名单请求不应询问用户，Confirmer 调用: %+v", reqs)
	}
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "request_denied", "平台拒绝了该请求")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeRequestDenied {
		t.Fatalf("错误码 = %q", CodeOf(err))
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || len(actions[0].Confirmations) != 1 {
		t.Fatalf("动作审计错误: %+v", actions)
	}
	c := actions[0].Confirmations[0]
	if c.Allow || c.Reason != "blocked" || c.URL != "https://www.bank.example/transfer" {
		t.Fatalf("黑名单确认明细错误: %+v", c)
	}
}

func TestWSSConfirmRequestTimeoutDenies(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.ConfirmTimeout = 60 * time.Millisecond
		o.Confirmer = allowDomainConfirmer(log, func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		})
	})
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-timeout-conf", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-timeout-conf|1", "requestId": "r-timeout-conf", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	cr := ext.expectType("confirm_result", 3*time.Second)
	if cr["allow"] != false {
		t.Fatalf("确认超时必须 allow=false（不能自动放行）: %v", cr)
	}
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "request_denied", "平台未在时限内确认请求")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeRequestDenied {
		t.Fatalf("错误码 = %q", CodeOf(err))
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || len(actions[0].Confirmations) != 1 {
		t.Fatalf("动作审计错误: %+v", actions)
	}
	c := actions[0].Confirmations[0]
	if c.Allow || c.Reason != "timeout" {
		t.Fatalf("超时确认明细错误: %+v", c)
	}
}

func TestWSSConfirmRequestDuplicateApprovalDenied(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-dup-appr", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	req := map[string]any{
		"type": "confirm_request", "approvalId": "r-dup-appr|1", "requestId": "r-dup-appr", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	}
	ext.send(req)
	if cr := ext.expectType("confirm_result", 3*time.Second); cr["allow"] != true {
		t.Fatalf("首次确认应允许: %v", cr)
	}
	// 同一 approvalId 再次请求：必须拒绝，且不再次询问用户。
	ext.send(req)
	if cr := ext.expectType("confirm_result", 3*time.Second); cr["allow"] != false {
		t.Fatalf("重复 approvalId 必须 allow=false: %v", cr)
	}
	// 网络确认只询问一次（加域级授权共 2 次）。
	if reqs := log.list(); len(reqs) != 2 {
		t.Fatalf("Confirmer 调用次数 = %d，want 2", len(reqs))
	}
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "request_denied", "平台拒绝了该请求")
	_, _ = call.wait(t, 3*time.Second)
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || len(actions[0].Confirmations) != 2 {
		t.Fatalf("动作审计确认明细数错误: %+v", actions)
	}
	reasons := []string{actions[0].Confirmations[0].Reason, actions[0].Confirmations[1].Reason}
	if !(reasons[0] == "allowed" && reasons[1] == "duplicate") && !(reasons[0] == "duplicate" && reasons[1] == "allowed") {
		t.Fatalf("确认明细 reason 错误: %v", reasons)
	}
}

func TestWSSConfirmRequestScriptSHAMismatchRevokes(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-badsha", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, _ := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-badsha|1", "requestId": "r-badsha", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": strings.Repeat("0", 64), "at": time.Now().UnixMilli(),
	})
	_ = m
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeInvalidMessage {
		t.Fatalf("SHA 不匹配错误码 = %q，want invalid_message", CodeOf(err))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "协议错误吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
	if reqs := log.list(); len(reqs) != 1 {
		t.Fatalf("SHA 不匹配时不应询问网络请求，Confirmer 调用次数 = %d", len(reqs))
	}
}

// ---------------------------------------------------------------------------
// 超时、取消与断线清理
// ---------------------------------------------------------------------------

func TestWSSEvaluateTimeoutClosesConnectionAndClearsGrants(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = allowDomainConfirmer(log, nil)
		o.ResultGrace = 80 * time.Millisecond
	})
	info, ext := env.connect()
	script := "while(true){}"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-timeout", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 40,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	_ = m
	_ = sha
	// 扩展不返回 result/error：桥接层超时（timeoutMs + grace）后必须失败并关闭连接（协议无 cancel 指令）。
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeTimeout {
		t.Fatalf("错误码 = %q，want timeout", CodeOf(err))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "超时后断开清理", func() bool {
		_, connected, _ := env.bridge.sessionProbe(info.SessionID)
		return !connected
	})
	// 审计：grant + 超时动作；脚本全文与 SHA 保留。
	recs := env.audit.waitFor(t, 2*time.Second, func(r []AuditRecord) bool { return len(auditsByKind(r, AuditKindAction)) >= 1 })
	actions := auditsByKind(recs, AuditKindAction)
	a := actions[0]
	if a.Outcome != OutcomeError || a.ErrorCode != CodeTimeout || a.Script != script || a.ScriptSHA256 != ScriptSHA256(script) {
		t.Fatalf("超时审计错误: %+v", a)
	}
	act := activityOf(t, env.bridge, env.user)
	if evals := findActivity(act, "evaluate"); len(evals) != 1 || evals[0].Outcome != OutcomeError || !strings.Contains(string(evals[0].Result), "timeout") {
		t.Fatalf("超时活动错误: %+v", evals)
	}
	// 断开后授权失效：此时未连接。
	if _, err := env.bridge.Evaluate(context.Background(), EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-after-timeout", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	}); CodeOf(err) != CodeNotConnected {
		t.Fatalf("超时断开后错误码 = %q，want not_connected", CodeOf(err))
	}
	// 重连后同一 origin 必须重新做域级授权。
	ext2 := env.dial(info.SessionID)
	ext2.auth(info.Token)
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-reconnect", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m2, sha2 := ext2.recvEvaluate(testScript, testPageURL)
	ext2.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha2, "ok")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatalf("重连后 Evaluate: %v", err)
	}
	domainCalls := 0
	for _, r := range log.list() {
		if r.Kind == ConfirmDomainGrant {
			domainCalls++
		}
	}
	if domainCalls != 2 {
		t.Fatalf("断开后授权应失效，域级授权确认次数 = %d，want 2", domainCalls)
	}
}

func TestWSSExtensionReportedTimeoutKeepsConnection(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "await new Promise(()=>{})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-ext-timeout", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 500,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	// 扩展自己遵守 timeoutMs 并返回 timeout 错误：连接保持，授权保持。
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "timeout", "脚本执行超时（500ms）")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeTimeout {
		t.Fatalf("错误码 = %q，want timeout", CodeOf(err))
	}
	recs := env.audit.list()
	actions := auditsByKind(recs, AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeError || actions[0].ErrorCode != CodeTimeout {
		t.Fatalf("扩展超时审计错误: %+v", actions)
	}
	// 连接仍可用，且同一 origin 不再重新确认域级授权。
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-after-ext-timeout", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m2, sha2 := ext.recvEvaluate(testScript, testPageURL)
	ext.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha2, "ok")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatalf("扩展超时后下一次 Evaluate: %v", err)
	}
	if n := len(log.list()); n != 1 {
		t.Fatalf("扩展超时不应清除域级授权，Confirmer 调用次数 = %d", n)
	}
}

func TestWSSDisconnectFailsInflightAndClearsGrants(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "await fetch('/slow')"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-drop", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	ext.recvEvaluate(script, testPageURL)
	// 扩展在脚本执行中直接断开连接。
	_ = ext.conn.Close()
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeSessionClosed {
		t.Fatalf("断线在途请求错误码 = %q，want session_closed", CodeOf(err))
	}
	waitFor(t, 2*time.Second, "断线清理连接与授权", func() bool {
		exists, connected, grants := env.bridge.sessionProbe(info.SessionID)
		return exists && !connected && grants == 0
	})
	// 在途动作必须留审计（脚本全文 + SHA）与活动记录。
	recs := env.audit.waitFor(t, 2*time.Second, func(r []AuditRecord) bool { return len(auditsByKind(r, AuditKindAction)) >= 1 })
	actions := auditsByKind(recs, AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeError || actions[0].ErrorCode != CodeSessionClosed ||
		actions[0].Script != script || actions[0].ScriptSHA256 != ScriptSHA256(script) {
		t.Fatalf("断线动作审计错误: %+v", actions)
	}
	// 会话仍在（TTL 内）但未连接；重连后需重新域级授权。
	if env.bridge.sessionCount() != 1 {
		t.Fatalf("普通断开不应移除会话，sessionCount = %d", env.bridge.sessionCount())
	}
	if _, err := env.bridge.Evaluate(context.Background(), EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-while-down", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	}); CodeOf(err) != CodeNotConnected {
		t.Fatalf("断开期间错误码 = %q，want not_connected", CodeOf(err))
	}
	ext2 := env.dial(info.SessionID)
	ext2.auth(info.Token)
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-after-drop", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m2, sha2 := ext2.recvEvaluate(testScript, testPageURL)
	ext2.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha2, "ok")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatalf("重连后 Evaluate: %v", err)
	}
	domainCalls := 0
	for _, r := range log.list() {
		if r.Kind == ConfirmDomainGrant {
			domainCalls++
		}
	}
	if domainCalls != 2 {
		t.Fatalf("断线后域级授权应失效，域级确认次数 = %d，want 2", domainCalls)
	}
}

func TestWSSStopSessionFailsInflightAndRevokes(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "await fetch('/slow')"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-stop", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	ext.recvEvaluate(script, testPageURL)
	stopped, err := env.bridge.StopSession(context.Background(), info.SessionID, env.user, false)
	if err != nil || !stopped {
		t.Fatalf("StopSession = %v, %v", stopped, err)
	}
	_, evalErr := call.wait(t, 3*time.Second)
	if CodeOf(evalErr) != CodeSessionClosed {
		t.Fatalf("停止会话在途请求错误码 = %q，want session_closed", CodeOf(evalErr))
	}
	ext.expectCloseMessage(2 * time.Second)
	ext.expectClosed(2 * time.Second)
	if env.bridge.sessionCount() != 0 {
		t.Fatalf("停止后会话数 = %d", env.bridge.sessionCount())
	}
	// 停止后会话不可用：旧令牌重连失败。
	ext2 := env.dial(info.SessionID)
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext2.expectType("auth_error", 2*time.Second)
	ext2.expectClosed(2 * time.Second)
	// 活动时间线保留（内存环形缓冲），可看到会话停止前的动作。
	act := activityOf(t, env.bridge, env.user)
	if evals := findActivity(act, "evaluate"); len(evals) != 1 || !strings.Contains(string(evals[0].Result), "session_closed") {
		t.Fatalf("停止后活动时间线错误: %+v", evals)
	}
	// 预留：停止会话后不应再有连接/在途请求。
	waitFor(t, 2*time.Second, "停止清理", func() bool {
		exists, _, _ := env.bridge.sessionProbe(info.SessionID)
		return !exists
	})
}

func TestWSSSessionExpiryFailsInflight(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.CleanupInterval = 10 * time.Millisecond
		o.Confirmer = allowDomainConfirmer(log, nil)
	})
	info, err := env.bridge.StartSession(context.Background(), StartSessionRequest{UserID: env.user, TTL: 250 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ext := env.dial(info.SessionID)
	ext.auth(info.Token)
	script := "await fetch('/slow')"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-expire", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	ext.recvEvaluate(script, testPageURL)
	_, evalErr := call.wait(t, 3*time.Second)
	if CodeOf(evalErr) != CodeSessionExpired {
		t.Fatalf("过期在途请求错误码 = %q，want session_expired", CodeOf(evalErr))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "过期清理会话", func() bool { return env.bridge.sessionCount() == 0 })
	act := activityOf(t, env.bridge, env.user)
	if evals := findActivity(act, "evaluate"); len(evals) != 1 || !strings.Contains(string(evals[0].Result), "session_expired") {
		t.Fatalf("过期活动记录错误: %+v", evals)
	}
}

func TestWSSConfirmCancelledOnDisconnect(t *testing.T) {
	log := &confirmLog{}
	networkStarted := make(chan struct{}, 1)
	env := newBridgeEnv(t, func(o *Options) {
		o.ConfirmTimeout = 5 * time.Second
		o.Confirmer = allowDomainConfirmer(log, func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			select {
			case networkStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return false, ctx.Err()
		})
	})
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-cancel-conf", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	_, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-cancel-conf|1", "requestId": "r-cancel-conf", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	select {
	case <-networkStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Confirmer 未收到网络确认请求")
	}
	_ = ext.conn.Close()
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeSessionClosed {
		t.Fatalf("断线时在途请求错误码 = %q，want session_closed", CodeOf(err))
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 {
		t.Fatalf("动作审计数 = %d", len(actions))
	}
	if len(actions[0].Confirmations) != 1 {
		t.Fatalf("断线取消的确认应并入动作审计: %+v", actions[0].Confirmations)
	}
	c := actions[0].Confirmations[0]
	if c.Allow || c.Reason != "cancelled" {
		t.Fatalf("断线取消的确认应 allow=false reason=cancelled: %+v", c)
	}
	act := activityOf(t, env.bridge, env.user)
	confirms := findActivity(act, "confirm")
	if len(confirms) != 1 || confirms[0].Outcome != OutcomeDenied || !strings.Contains(string(confirms[0].Result), "cancelled") {
		t.Fatalf("取消确认活动错误: %+v", confirms)
	}
}

// ---------------------------------------------------------------------------
// origin / SHA / tab 校验
// ---------------------------------------------------------------------------

func TestWSSActivityOriginMismatchRevokes(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "document.cookie"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-mismatch", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m := ext.expectType("evaluate", 2*time.Second)
	sha := ScriptSHA256(script)
	// activity 上报的页面来源与授权来源不一致（例如扩展被篡改或被页面诱导）。
	ext.send(map[string]any{
		"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": m["tabId"],
		"url": "https://evil.example.com/steal", "title": "x", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeOriginMismatch {
		t.Fatalf("origin 不一致错误码 = %q，want origin_mismatch", CodeOf(err))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "origin 不一致吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeDenied || actions[0].ErrorCode != CodeOriginMismatch || actions[0].URL != "https://evil.example.com/steal" {
		t.Fatalf("origin 不一致审计错误: %+v", actions)
	}
	if actions[0].Script != script || actions[0].ScriptSHA256 != sha {
		t.Fatalf("origin 不一致审计应保留脚本全文与 SHA: %+v", actions[0])
	}
	// 会话已吊销：重连认证失败。
	ext2 := env.dial(info.SessionID)
	ext2.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	ext2.expectType("auth_error", 2*time.Second)
	ext2.expectClosed(2 * time.Second)
}

func TestWSSResultOriginMismatchRevokes(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "document.cookie"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-res-mismatch", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	// result 声称的执行 URL 来自未授权来源。
	ext.replyResult(m["requestId"], m["tabId"], "https://evil.example.com/", sha, "stolen")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeOriginMismatch {
		t.Fatalf("result origin 不一致错误码 = %q", CodeOf(err))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "result origin 不一致吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeDenied || actions[0].ErrorCode != CodeOriginMismatch || actions[0].URL != "https://evil.example.com/" {
		t.Fatalf("result origin 不一致审计错误: %+v", actions)
	}
}

func TestWSSScriptSHAMismatchRevokes(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, ext *testExtension, m map[string]any, sha string)
	}{
		{"activity sha 不匹配", func(t *testing.T, ext *testExtension, m map[string]any, sha string) {
			ext.send(map[string]any{
				"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": m["tabId"],
				"url": testPageURL, "title": "测试页", "scriptSha256": strings.Repeat("0", 64), "at": time.Now().UnixMilli(),
			})
		}},
		{"result sha 不匹配", func(t *testing.T, ext *testExtension, m map[string]any, sha string) {
			ext.send(map[string]any{"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": m["tabId"], "url": testPageURL, "title": "测试页", "scriptSha256": sha, "at": time.Now().UnixMilli()})
			ext.replyResult(m["requestId"], m["tabId"], testPageURL, strings.Repeat("0", 64), "x")
		}},
		{"error sha 不匹配", func(t *testing.T, ext *testExtension, m map[string]any, sha string) {
			ext.send(map[string]any{"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": m["tabId"], "url": testPageURL, "title": "测试页", "scriptSha256": sha, "at": time.Now().UnixMilli()})
			ext.replyError(m["requestId"], m["tabId"], testPageURL, strings.Repeat("0", 64), "evaluation_failed", "x")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := &confirmLog{}
			env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
			info, ext := env.connect()
			script := "document.title"
			call := startEval(env.bridge, EvaluateRequest{
				SessionID: info.SessionID, UserID: env.user, RequestID: "r-sha", TabID: testTabID,
				ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
			})
			m, sha := ext.recvEvaluate(script, testPageURL)
			tc.run(t, ext, m, sha)
			_, err := call.wait(t, 3*time.Second)
			if CodeOf(err) != CodeInvalidMessage {
				t.Fatalf("SHA 不匹配错误码 = %q，want invalid_message", CodeOf(err))
			}
			ext.expectClosed(2 * time.Second)
			waitFor(t, 2*time.Second, "SHA 不匹配吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
			actions := auditsByKind(env.audit.list(), AuditKindAction)
			if len(actions) != 1 || actions[0].ErrorCode != CodeInvalidMessage {
				t.Fatalf("SHA 不匹配审计错误: %+v", actions)
			}
		})
	}
}

func TestWSSActivityTabMismatchRevokes(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "document.title"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-tab", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": testTabID + 1,
		"url": testPageURL, "title": "测试页", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeInvalidMessage {
		t.Fatalf("tabId 不匹配错误码 = %q，want invalid_message", CodeOf(err))
	}
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "tabId 不匹配吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
}

func TestWSSExtensionOriginChangedErrorIsAccepted(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	script := "await new Promise(r=>setTimeout(r, 100))"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-nav", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	m, sha := ext.recvEvaluate(script, testPageURL)
	// 扩展在脚本执行期间页面导航到未授权来源，按扩展实际行为回 origin_changed（README 错误码表未列出）。
	ext.replyError(m["requestId"], m["tabId"], "https://evil.example.com/landing", sha, "origin_changed", "页面在操作期间跳转到未授权来源")
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeOriginChanged {
		t.Fatalf("错误码 = %q，want origin_changed", CodeOf(err))
	}
	// 这是扩展主动上报的安全事件，不是协议违规：连接保留（授权保留）。
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeError || actions[0].ErrorCode != CodeOriginChanged ||
		actions[0].URL != "https://evil.example.com/landing" {
		t.Fatalf("origin_changed 审计错误: %+v", actions)
	}
	if env.bridge.sessionCount() != 1 {
		t.Fatal("origin_changed 不应吊销会话")
	}
	// 后续 evaluate 仍可执行，且不重新确认域级授权。
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-nav-2", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m2, sha2 := ext.recvEvaluate(testScript, testPageURL)
	ext.replyResult(m2["requestId"], m2["tabId"], testPageURL, sha2, "ok")
	if _, err := call2.wait(t, 3*time.Second); err != nil {
		t.Fatalf("后续 Evaluate: %v", err)
	}
	if n := len(log.list()); n != 1 {
		t.Fatalf("Confirmer 调用次数 = %d，want 1", n)
	}
}

func TestWSSUnknownRequestIDMessageRevokes(t *testing.T) {
	env := newBridgeEnv(t, nil)
	_, ext := env.connect()
	ext.send(map[string]any{"type": "result", "requestId": "ghost", "ok": true, "value": 1, "url": "https://crm.example.com/", "tabId": 1, "scriptSha256": "x", "at": 1})
	ext.expectCloseMessage(2 * time.Second)
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "未知 requestId 吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
}

// ---------------------------------------------------------------------------
// requestId 去重与同一 tab 并发
// ---------------------------------------------------------------------------

func TestWSSDuplicateRequestIDAndTabBusy(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	ctx := context.Background()

	// 1) 顺序重复：同一 requestId 第二次必须 duplicate_request，且不下发。
	call1 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-dup", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	m1, sha1 := ext.recvEvaluate(testScript, testPageURL)
	// 2) 在途重复：第一个请求未完成时，同一 requestId → duplicate_request。
	if _, err := env.bridge.Evaluate(ctx, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-dup", TabID: 13,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	}); CodeOf(err) != CodeDuplicateRequest {
		t.Fatalf("在途重复 requestId 错误码 = %q，want duplicate_request", CodeOf(err))
	}
	// 3) 同一 tab 并发 → tab_busy（不同 requestId）。
	if _, err := env.bridge.Evaluate(ctx, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-busy", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	}); CodeOf(err) != CodeTabBusy {
		t.Fatalf("同一 tab 并发错误码 = %q，want tab_busy", CodeOf(err))
	}
	ext.replyResult(m1["requestId"], m1["tabId"], testPageURL, sha1, "one")
	if _, err := call1.wait(t, 3*time.Second); err != nil {
		t.Fatalf("第一个请求应成功: %v", err)
	}
	// 4) 完成后的重复 requestId → duplicate_request。
	if _, err := env.bridge.Evaluate(ctx, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-dup", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	}); CodeOf(err) != CodeDuplicateRequest {
		t.Fatalf("完成后的重复 requestId 错误码 = %q，want duplicate_request", CodeOf(err))
	}
	// 不应有任何额外 evaluate 下发。
	if m, rerr := ext.recv(120 * time.Millisecond); rerr == nil {
		t.Fatalf("重复/忙碌请求不应下发 evaluate，收到: %v", m)
	}
	// 被 tab_busy 拒绝的 requestId 未被消费，可重新使用（完成后再试）。
	callBusy := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-busy", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
	})
	mBusy, shaBusy := ext.recvEvaluate(testScript, testPageURL)
	ext.replyResult(mBusy["requestId"], mBusy["tabId"], testPageURL, shaBusy, "two")
	if _, err := callBusy.wait(t, 3*time.Second); err != nil {
		t.Fatalf("tab_busy 后重试应成功: %v", err)
	}
}

func TestWSSConcurrentDifferentTabs(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	c1 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-tab-a", TabID: 12,
		ExpectedOrigin: testOrigin, Script: "document.title", TimeoutMS: 3000,
	})
	m1, sha1 := ext.recvEvaluate("document.title", "https://crm.example.com/a")
	c2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-tab-b", TabID: 13,
		ExpectedOrigin: testOrigin, Script: "document.URL", TimeoutMS: 3000,
	})
	m2, sha2 := ext.recvEvaluate("document.URL", "https://crm.example.com/b")
	// 逆序返回结果：两个 tab 互不阻塞。
	ext.replyResult(m2["requestId"], m2["tabId"], "https://crm.example.com/b", sha2, "b")
	ext.replyResult(m1["requestId"], m1["tabId"], "https://crm.example.com/a", sha1, "a")
	r1, err := c1.wait(t, 3*time.Second)
	if err != nil {
		t.Fatalf("tab 12 Evaluate: %v", err)
	}
	r2, err := c2.wait(t, 3*time.Second)
	if err != nil {
		t.Fatalf("tab 13 Evaluate: %v", err)
	}
	if r1.URL != "https://crm.example.com/a" || r2.URL != "https://crm.example.com/b" {
		t.Fatalf("结果串台: %+v / %+v", r1, r2)
	}
}

// ---------------------------------------------------------------------------
// 策略推送
// ---------------------------------------------------------------------------

func TestWSSPolicyUpdatePushedToSessions(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	info, ext := env.connect()
	ctx := context.Background()

	// 推送新策略。
	if err := env.bridge.ApplyPolicy(ctx, []string{"*.bank.example", "gov.cn", "*.Example.ORG"}); err != nil {
		t.Fatalf("ApplyPolicy: %v", err)
	}
	pm := ext.expectType("policy", 2*time.Second)
	hosts, ok := pm["blockedHosts"].([]any)
	if !ok || len(hosts) != 3 || hosts[0] != "*.bank.example" || hosts[2] != "*.example.org" {
		t.Fatalf("policy 推送内容错误: %v", pm)
	}

	// 新策略立即对服务器侧生效：example.org 被拦截。
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-policy", TabID: testTabID,
		ExpectedOrigin: "https://www.example.org", Script: testScript, TimeoutMS: 1000,
	})
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeSiteForbidden {
		t.Fatalf("策略更新后错误码 = %q，want site_forbidden", CodeOf(err))
	}
	if m, rerr := ext.recv(120 * time.Millisecond); rerr == nil {
		t.Fatalf("被策略拦截的请求不应下发 evaluate: %v", m)
	}

	// 非法更新：返回错误、不推送、不改快照。
	if err := env.bridge.ApplyPolicy(ctx, []string{"https://bad"}); err == nil {
		t.Fatal("非法策略应报错")
	}
	if m, rerr := ext.recv(120 * time.Millisecond); rerr == nil {
		t.Fatalf("非法策略不应推送: %v", m)
	}

	// 显式空数组：blockedHosts 为 []（不是 null）。
	if err := env.bridge.ApplyPolicy(ctx, []string{}); err != nil {
		t.Fatalf("空策略 ApplyPolicy: %v", err)
	}
	pm2 := ext.expectType("policy", 2*time.Second)
	raw2, _ := json.Marshal(pm2["blockedHosts"])
	if string(raw2) != "[]" {
		t.Fatalf("空策略 blockedHosts 应序列化为 []，got %s", raw2)
	}

	// 新会话的 auth_ok 使用最新策略快照。
	info3 := env.startSession("")
	ext3 := env.dial(info3.SessionID)
	ext3.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": info3.Token, "version": "0.1.0"})
	aok := ext3.expectType("auth_ok", 2*time.Second)
	rawHosts, _ := json.Marshal(aok["blockedHosts"])
	if string(rawHosts) != "[]" {
		t.Fatalf("新会话 auth_ok.blockedHosts 应为 []，got %s", rawHosts)
	}
}

// ---------------------------------------------------------------------------
// 审计写入失败 fail-closed
// ---------------------------------------------------------------------------

func TestWSSAuditFailureFailsClosed(t *testing.T) {
	t.Run("域级授权审计失败则不授权、不下发脚本", func(t *testing.T) {
		log := &confirmLog{}
		env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
		info, ext := env.connect()
		env.audit.setFailOn(func(rec AuditRecord) error {
			if rec.Kind == AuditKindGrant {
				return errors.New("审计库不可用")
			}
			return nil
		})
		call := startEval(env.bridge, EvaluateRequest{
			SessionID: info.SessionID, UserID: env.user, RequestID: "r-audit-grant", TabID: testTabID,
			ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
		})
		_, err := call.wait(t, 3*time.Second)
		if CodeOf(err) != CodeAuditFailed {
			t.Fatalf("授权审计失败错误码 = %q，want audit_failed", CodeOf(err))
		}
		if m, rerr := ext.recv(150 * time.Millisecond); rerr == nil {
			t.Fatalf("审计失败时不应下发 evaluate: %v", m)
		}
		if _, _, grants := env.bridge.sessionProbe(info.SessionID); grants != 0 {
			t.Fatal("审计失败时不能写入域级授权")
		}
		// 恢复审计后重试（新 requestId）：需重新确认域级授权。
		env.audit.setFailOn(nil)
		call2 := startEval(env.bridge, EvaluateRequest{
			SessionID: info.SessionID, UserID: env.user, RequestID: "r-audit-grant-2", TabID: testTabID,
			ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
		})
		m, sha := ext.recvEvaluate(testScript, testPageURL)
		ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "ok")
		if _, err := call2.wait(t, 3*time.Second); err != nil {
			t.Fatalf("审计恢复后 Evaluate: %v", err)
		}
		domain := 0
		for _, r := range log.list() {
			if r.Kind == ConfirmDomainGrant {
				domain++
			}
		}
		if domain != 2 {
			t.Fatalf("域级确认次数 = %d，want 2", domain)
		}
	})

	t.Run("动作审计失败则不返回成功并关闭连接", func(t *testing.T) {
		log := &confirmLog{}
		env := newBridgeEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
		info, ext := env.connect()
		env.audit.setFailOn(func(rec AuditRecord) error {
			if rec.Kind == AuditKindAction {
				return errors.New("审计库不可用")
			}
			return nil
		})
		call := startEval(env.bridge, EvaluateRequest{
			SessionID: info.SessionID, UserID: env.user, RequestID: "r-audit-action", TabID: testTabID,
			ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 1000,
		})
		m, sha := ext.recvEvaluate(testScript, testPageURL)
		ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "ok")
		_, err := call.wait(t, 3*time.Second)
		if CodeOf(err) != CodeAuditFailed {
			t.Fatalf("动作审计失败错误码 = %q，want audit_failed", CodeOf(err))
		}
		// fail-closed：不再允许继续在该连接上执行未审计的动作。
		ext.expectClosed(2 * time.Second)
		waitFor(t, 2*time.Second, "审计失败后断开", func() bool {
			_, connected, _ := env.bridge.sessionProbe(info.SessionID)
			return !connected
		})
		// 活动记录应体现失败（不谎报成功）。
		act := activityOf(t, env.bridge, env.user)
		evals := findActivity(act, "evaluate")
		if len(evals) != 1 || evals[0].Outcome != OutcomeError || !strings.Contains(string(evals[0].Result), "audit_failed") {
			t.Fatalf("审计失败活动记录错误: %+v", evals)
		}
	})
}

// ---------------------------------------------------------------------------
// 服务端心跳 ping / 扩展 pong
// ---------------------------------------------------------------------------

func TestWSSServerPingAndExtensionPong(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.PingInterval = 25 * time.Millisecond
		o.Confirmer = allowDomainConfirmer(log, nil)
	})
	info, ext := env.connect()
	// 收到服务端 ping 并回 pong。
	ping := ext.expectType("ping", 2*time.Second)
	if ping["at"] == nil {
		t.Fatalf("ping 应带 at: %v", ping)
	}
	ext.send(map[string]any{"type": "pong", "at": time.Now().UnixMilli()})

	// 扩展自己的 ping 不应得到 pong（扩展未处理 pong）。
	ext.send(map[string]any{"type": "ping", "at": time.Now().UnixMilli()})

	// 在心跳持续期间完成一次 evaluate：收到 ping 就回 pong，收到其他消息（evaluate）时停止等待。
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-ping", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 3000,
	})
	var evalMsg map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for {
		m, err := ext.recv(time.Until(deadline))
		if err != nil {
			t.Fatalf("等待 evaluate 失败: %v", err)
		}
		switch m["type"] {
		case "ping":
			ext.send(map[string]any{"type": "pong", "at": time.Now().UnixMilli()})
		case "pong":
			t.Fatalf("服务端不应回复扩展的 ping（扩展会当作未知指令报错）: %v", m)
		case "evaluate":
			evalMsg = m
		default:
			t.Fatalf("意外消息: %v", m)
		}
		if evalMsg != nil {
			break
		}
	}
	sha := ScriptSHA256(testScript)
	ext.send(map[string]any{
		"type": "activity", "phase": "start", "requestId": evalMsg["requestId"], "tabId": evalMsg["tabId"],
		"url": testPageURL, "title": "测试页", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	ext.replyResult(evalMsg["requestId"], evalMsg["tabId"], testPageURL, sha, "ok")
	// 读取 evaluate 结果时继续回应 ping。
	for {
		select {
		case <-call.done:
			if call.err != nil {
				t.Fatalf("Evaluate: %v", call.err)
			}
			return
		case <-time.After(20 * time.Millisecond):
			// 非阻塞地清理服务端 ping，避免 socket 缓冲堆积。
			if m, err := ext.recv(10 * time.Millisecond); err == nil && m["type"] == "ping" {
				ext.send(map[string]any{"type": "pong", "at": time.Now().UnixMilli()})
			}
		}
	}
}

func TestWSSEvaluateContextCancel(t *testing.T) {
	log := &confirmLog{}
	networkStarted := make(chan struct{}, 1)
	env := newBridgeEnv(t, func(o *Options) {
		o.ConfirmTimeout = 5 * time.Second
		o.Confirmer = allowDomainConfirmer(log, func(ctx context.Context, req ConfirmationRequest) (bool, error) {
			select {
			case networkStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return false, ctx.Err()
		})
	})
	info, ext := env.connect()
	script := "fetch('/api/orders', {method:'POST'})"
	callCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := env.bridge.Evaluate(callCtx, EvaluateRequest{
			SessionID: info.SessionID, UserID: env.user, RequestID: "r-cancel-eval", TabID: testTabID,
			ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 30000,
		})
		done <- err
	}()
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-cancel-eval|1", "requestId": "r-cancel-eval", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	select {
	case <-networkStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Confirmer 未收到网络确认请求")
	}
	_ = m
	cancel()
	var err error
	select {
	case err = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消后 Evaluate 未返回")
	}
	if CodeOf(err) != CodeCancelled {
		t.Fatalf("取消错误码 = %q，want cancelled", CodeOf(err))
	}
	// 协议无 cancel 指令：取消通过关闭连接让扩展终止脚本，域级授权随断开失效。
	ext.expectClosed(2 * time.Second)
	waitFor(t, 2*time.Second, "取消后断开清理", func() bool {
		_, connected, grants := env.bridge.sessionProbe(info.SessionID)
		return !connected && grants == 0
	})
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 {
		t.Fatalf("动作审计数 = %d", len(actions))
	}
	a := actions[0]
	if a.Outcome != OutcomeError || a.ErrorCode != CodeCancelled || a.Script != script || a.ScriptSHA256 != sha {
		t.Fatalf("取消动作审计错误: %+v", a)
	}
	if len(a.Confirmations) != 1 || a.Confirmations[0].Allow || a.Confirmations[0].Reason != "cancelled" {
		t.Fatalf("取消时应把在途逐次确认记为 cancelled 拒绝: %+v", a.Confirmations)
	}
	act := activityOf(t, env.bridge, env.user)
	if confirms := findActivity(act, "confirm"); len(confirms) != 1 || confirms[0].Outcome != OutcomeDenied {
		t.Fatalf("取消确认活动错误: %+v", confirms)
	}
	if evals := findActivity(act, "evaluate"); len(evals) != 1 || !strings.Contains(string(evals[0].Result), "cancelled") {
		t.Fatalf("取消评估活动错误: %+v", evals)
	}
}
