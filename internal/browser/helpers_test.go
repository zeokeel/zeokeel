package browser

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/websocket"
)

func tokenHashHex(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// auditRecorder 是 Auditor 的内存实现，供测试检查审计记录与模拟写入失败。
type auditRecorder struct {
	mu      sync.Mutex
	items   []AuditRecord
	failErr error
	failOn  func(AuditRecord) error
}

func (a *auditRecorder) WriteBrowserAudit(_ context.Context, rec AuditRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failErr != nil {
		return a.failErr
	}
	if a.failOn != nil {
		if err := a.failOn(rec); err != nil {
			return err
		}
	}
	a.items = append(a.items, rec)
	return nil
}

func (a *auditRecorder) setFailOn(fn func(AuditRecord) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failOn = fn
}

func (a *auditRecorder) list() []AuditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AuditRecord(nil), a.items...)
}

func (a *auditRecorder) setFail(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failErr = err
}

func (a *auditRecorder) waitFor(t *testing.T, timeout time.Duration, pred func([]AuditRecord) bool) []AuditRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		items := a.list()
		if pred(items) {
			return items
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待审计记录超时：当前 %d 条", len(items))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// confirmFunc 是 Confirmer 的函数适配器。
type confirmFunc func(ctx context.Context, req ConfirmationRequest) (bool, error)

func (f confirmFunc) Confirm(ctx context.Context, req ConfirmationRequest) (bool, error) {
	return f(ctx, req)
}

// confirmLog 记录 Confirmer 收到的全部请求。
type confirmLog struct {
	mu   sync.Mutex
	reqs []ConfirmationRequest
}

func (l *confirmLog) add(req ConfirmationRequest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, req)
}

func (l *confirmLog) list() []ConfirmationRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ConfirmationRequest(nil), l.reqs...)
}

// bridgeEnv 是 WSS 端到端测试环境：httptest TLS 服务器 + Bridge + 内存审计。
type bridgeEnv struct {
	t      *testing.T
	srv    *httptest.Server
	bridge *Bridge
	audit  *auditRecorder
	user   uuid.UUID
	other  uuid.UUID
}

func newBridgeEnv(t *testing.T, mutate func(*Options)) *bridgeEnv {
	t.Helper()
	rec := &auditRecorder{}
	var br *Bridge
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if br == nil {
			http.Error(w, "bridge 尚未就绪", http.StatusServiceUnavailable)
			return
		}
		br.Handler().ServeHTTP(w, r)
	}))
	srv.StartTLS()
	opts := Options{
		PublicURL:        srv.URL,
		Auditor:          rec,
		BlockedHosts:     []string{"*.bank.example", "gov.cn"},
		SessionTTL:       5 * time.Minute,
		AuthTimeout:      2 * time.Second,
		IdleTimeout:      10 * time.Second,
		PingInterval:     -1, // 测试默认关闭服务端心跳，避免干扰消息顺序
		ConfirmTimeout:   2 * time.Second,
		ResultGrace:      300 * time.Millisecond,
		CleanupInterval:  20 * time.Millisecond,
		ActivityCapacity: 200,
	}
	if mutate != nil {
		mutate(&opts)
	}
	b, err := New(opts)
	if err != nil {
		srv.Close()
		t.Fatalf("New: %v", err)
	}
	br = b
	t.Cleanup(func() {
		_ = b.Close()
		srv.Close()
	})
	return &bridgeEnv{t: t, srv: srv, bridge: b, audit: rec, user: uuid.Must(uuid.NewV7()), other: uuid.Must(uuid.NewV7())}
}

func (e *bridgeEnv) startSession(taskID string) SessionInfo {
	e.t.Helper()
	info, err := e.bridge.StartSession(context.Background(), StartSessionRequest{UserID: e.user, TaskID: taskID})
	if err != nil {
		e.t.Fatalf("StartSession: %v", err)
	}
	return info
}

func (e *bridgeEnv) wsURL(sessionID string) string {
	e.t.Helper()
	u, err := url.Parse(e.srv.URL)
	if err != nil {
		e.t.Fatal(err)
	}
	return "wss://" + u.Host + "/browser/bridge?session=" + url.QueryEscape(sessionID)
}

// testExtension 模拟浏览器扩展的 WSS 客户端。
type testExtension struct {
	t       *testing.T
	conn    *websocket.Conn
	writeMu sync.Mutex
	session string
	token   string
	closed  bool
}

func (e *bridgeEnv) dial(sessionID string) *testExtension {
	e.t.Helper()
	cfg, err := websocket.NewConfig(e.wsURL(sessionID), "chrome-extension://test-extension-id")
	if err != nil {
		e.t.Fatalf("NewConfig: %v", err)
	}
	cfg.TlsConfig = &tls.Config{InsecureSkipVerify: true}
	cfg.Dialer = &net.Dialer{Timeout: 3 * time.Second}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		e.t.Fatalf("DialConfig: %v", err)
	}
	ext := &testExtension{t: e.t, conn: ws}
	e.t.Cleanup(func() { _ = ws.Close() })
	return ext
}

func (x *testExtension) send(v any) {
	x.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		x.t.Fatalf("marshal: %v", err)
	}
	x.writeMu.Lock()
	defer x.writeMu.Unlock()
	if err := websocket.Message.Send(x.conn, string(b)); err != nil {
		x.t.Fatalf("发送消息失败: %v", err)
	}
}

func (x *testExtension) sendRaw(raw string) error {
	x.writeMu.Lock()
	defer x.writeMu.Unlock()
	return websocket.Message.Send(x.conn, raw)
}

func (x *testExtension) recv(timeout time.Duration) (map[string]any, error) {
	_ = x.conn.SetReadDeadline(time.Now().Add(timeout))
	var raw string
	if err := websocket.Message.Receive(x.conn, &raw); err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (x *testExtension) mustRecv(timeout time.Duration) map[string]any {
	x.t.Helper()
	m, err := x.recv(timeout)
	if err != nil {
		x.t.Fatalf("读取服务端消息失败: %v", err)
	}
	return m
}

func (x *testExtension) expectType(typ string, timeout time.Duration) map[string]any {
	x.t.Helper()
	m := x.mustRecv(timeout)
	if got, _ := m["type"].(string); got != typ {
		x.t.Fatalf("消息类型 = %v，want %s（完整消息: %v）", m["type"], typ, m)
	}
	return m
}

// expectCloseMessage 读到 close 消息或连接关闭；返回是否收到 close 消息。
func (x *testExtension) expectCloseMessage(timeout time.Duration) bool {
	x.t.Helper()
	_ = x.conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		var raw string
		if err := websocket.Message.Receive(x.conn, &raw); err != nil {
			return false
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil && m["type"] == "close" {
			return true
		}
	}
}

// expectClosed 断言服务端关闭了连接（读到 EOF/错误）。
func (x *testExtension) expectClosed(timeout time.Duration) {
	x.t.Helper()
	_ = x.conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		var raw string
		err := websocket.Message.Receive(x.conn, &raw)
		if err != nil {
			return
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil && m["type"] == "close" {
			continue
		}
	}
}

// auth 发送 auth 并断言收到 auth_ok，然后发送 ready。
func (x *testExtension) auth(token string) map[string]any {
	x.t.Helper()
	x.send(map[string]any{"type": "auth", "protocol": ProtocolVersion, "token": token, "version": "0.1.0"})
	ok := x.expectType("auth_ok", 2*time.Second)
	x.send(map[string]any{"type": "ready", "protocol": ProtocolVersion, "version": "0.1.0"})
	return ok
}

// connect 完成一次标准连接：StartSession + dial + auth + ready。
func (e *bridgeEnv) connect() (SessionInfo, *testExtension) {
	e.t.Helper()
	info := e.startSession("")
	ext := e.dial(info.SessionID)
	ok := ext.auth(info.Token)
	if ok["protocol"] != float64(ProtocolVersion) {
		e.t.Fatalf("auth_ok.protocol = %v", ok["protocol"])
	}
	return info, ext
}

// evalCall 在独立协程中执行 Bridge.Evaluate。
type evalCall struct {
	res  *EvaluateResult
	err  error
	done chan struct{}
}

func startEval(b *Bridge, req EvaluateRequest) *evalCall {
	c := &evalCall{done: make(chan struct{})}
	go func() {
		c.res, c.err = b.Evaluate(context.Background(), req)
		close(c.done)
	}()
	return c
}

func (c *evalCall) wait(t *testing.T, timeout time.Duration) (*EvaluateResult, error) {
	t.Helper()
	select {
	case <-c.done:
		return c.res, c.err
	case <-time.After(timeout):
		t.Fatalf("等待 Evaluate 返回超时（%v）", timeout)
		return nil, nil
	}
}

// recvEvaluate 读取服务端下发的 evaluate 指令，并回复 activity start；返回收到的指令与脚本 SHA。
func (x *testExtension) recvEvaluate(script, url string) (map[string]any, string) {
	x.t.Helper()
	m := x.expectType("evaluate", 2*time.Second)
	if m["script"] != script {
		x.t.Fatalf("evaluate.script 不一致")
	}
	sha := ScriptSHA256(script)
	x.send(map[string]any{
		"type": "activity", "phase": "start", "requestId": m["requestId"], "tabId": m["tabId"],
		"url": url, "title": "测试页", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	return m, sha
}

// replyResult 回复成功结果。
func (x *testExtension) replyResult(requestID any, tabID any, url, sha string, value any) {
	x.t.Helper()
	x.send(map[string]any{
		"type": "result", "requestId": requestID, "ok": true, "value": value, "typeName": "string",
		"url": url, "title": "测试页", "tabId": tabID, "scriptSha256": sha, "durationMs": 7, "at": time.Now().UnixMilli(),
	})
}

// replyError 回复错误。
func (x *testExtension) replyError(requestID any, tabID any, url, sha, code, message string) {
	x.t.Helper()
	x.send(map[string]any{
		"type": "error", "requestId": requestID, "code": code, "message": message,
		"url": url, "tabId": tabID, "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
}

// waitFor 轮询直到条件成立。
func waitFor(t *testing.T, timeout time.Duration, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if pred() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func containsString(s, sub string) bool { return strings.Contains(s, sub) }
