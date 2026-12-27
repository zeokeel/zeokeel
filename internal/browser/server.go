package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/net/websocket"

	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/run"
)

// ---------------------------------------------------------------------------
// 协议 v1 帧定义（与 browser-extension/src/protocol.js、service-worker.js 对齐）
// ---------------------------------------------------------------------------

type authOKMessage struct {
	Type         string   `json:"type"`
	Protocol     int      `json:"protocol"`
	BlockedHosts []string `json:"blockedHosts"`
	// AssistantName 是助理名（标签组标题、页内横幅，取自品牌，ADR-475）。
	AssistantName string `json:"assistantName"`
	// Features 是平台支持的可选帧（如 user_stop），旧插件忽略。
	Features []string `json:"features"`
}

type authErrorMessage struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type policyMessage struct {
	Type         string   `json:"type"`
	BlockedHosts []string `json:"blockedHosts"`
}

type evaluateMessage struct {
	Type           string `json:"type"`
	RequestID      string `json:"requestId"`
	TabID          int    `json:"tabId"`
	ExpectedOrigin string `json:"expectedOrigin"`
	Script         string `json:"script"`
	TimeoutMS      int    `json:"timeoutMs"`
}

type confirmResultMessage struct {
	Type       string `json:"type"`
	ApprovalID string `json:"approvalId"`
	Allow      bool   `json:"allow"`
}

type pingMessage struct {
	Type string `json:"type"`
	At   int64  `json:"at"`
}

type closeFrame struct {
	Type string `json:"type"`
}

type readyInbound struct {
	Type      string          `json:"type"`
	Protocol  int             `json:"protocol"`
	Version   string          `json:"version"`
	ActiveTab json.RawMessage `json:"activeTab"`
}

type activityInbound struct {
	Type         string `json:"type"`
	Phase        string `json:"phase"`
	RequestID    string `json:"requestId"`
	TabID        int    `json:"tabId"`
	URL          string `json:"url"`
	Title        string `json:"title"`
	ScriptSHA256 string `json:"scriptSha256"`
	At           int64  `json:"at"`
}

type resultInbound struct {
	Type         string          `json:"type"`
	RequestID    string          `json:"requestId"`
	OK           *bool           `json:"ok"`
	Value        json.RawMessage `json:"value"`
	TypeName     string          `json:"typeName"`
	URL          string          `json:"url"`
	Title        string          `json:"title"`
	TabID        int             `json:"tabId"`
	ScriptSHA256 string          `json:"scriptSha256"`
	DurationMS   int             `json:"durationMs"`
	At           int64           `json:"at"`
}

type errorInbound struct {
	Type         string `json:"type"`
	RequestID    string `json:"requestId"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	URL          string `json:"url"`
	TabID        int    `json:"tabId"`
	ScriptSHA256 string `json:"scriptSha256"`
	At           int64  `json:"at"`
}

type confirmInbound struct {
	Type         string `json:"type"`
	ApprovalID   string `json:"approvalId"`
	RequestID    string `json:"requestId"`
	TabID        int    `json:"tabId"`
	Method       string `json:"method"`
	URL          string `json:"url"`
	ResourceType string `json:"resourceType"`
	ScriptSHA256 string `json:"scriptSha256"`
	At           int64  `json:"at"`
}

// connState 是一条已建立的 WSS 连接。
type connState struct {
	bridge   *Bridge
	ws       *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	writeMu  sync.Mutex
	closed   atomic.Bool
	authDone bool // 仅认证阶段与读循环使用
	// notifyClose 表示平台已从会话解绑该连接（停止/吊销/关闭功能）：无论谁最终关闭连接都要先发 close 帧，
	// 让扩展停止自动重连（读循环可能先于调用方关闭连接）。
	notifyClose atomic.Bool

	// 以下由 bridge.mu 保护。
	session *session
	// 以下由 bridge.mu 保护（读循环在锁内写）。
	ready       bool
	peerVersion string
	activeTab   json.RawMessage
}

// Handler 返回浏览器桥的 WSS HTTP 处理器（由 cmd/zeokeel 挂载到 /browser/bridge）。
//
// 说明：不校验 Origin 头——扩展的来源是 chrome-extension://<id>（x/net/websocket 的默认 checkOrigin 会拒绝），
// 且认证依赖 auth 消息中的高熵 token（非 Cookie），不存在跨站 WebSocket 劫持面；Origin 不能作为授权依据。
func (b *Bridge) Handler() http.Handler {
	return websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			b.serveConn(ws)
		},
	}
}

// readWSMessage 读一条入站消息。浏览器会把大消息（如约 2MB 的截图结果）拆成首帧 + 续帧发送，而
// x/net/websocket 每次只读一帧、不暴露 FIN 位（issue #5）。入站消息都是 JSON 对象，于是按 JSON 语法拼接：
// 逐帧喂给 json.Decoder，对象结束即一条消息结束；不是以 { 开头的消息不拼接，原样交给 handleMessage 判为非法。
// 拼接后的总长同样受 MaxMessageBytes 约束，超出时返回 websocket.ErrFrameTooLarge。
func readWSMessage(ws *websocket.Conn) ([]byte, error) {
	fs := &frameStream{ws: ws}
	if err := fs.next(); err != nil {
		return nil, err
	}
	if first := bytes.TrimLeft(fs.all, " \t\r\n"); len(first) == 0 || first[0] != '{' {
		return fs.all, nil
	}
	var v struct{}
	if err := json.NewDecoder(fs).Decode(&v); err != nil {
		var syn *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if !errors.As(err, &syn) && !errors.As(err, &typ) {
			return nil, err
		}
	}
	// 语法错误时也返回已收到的内容，由 handleMessage 按非法消息处理（记录日志并吊销会话）。
	return fs.all, nil
}

// frameStream 把一条消息的各帧依次作为 io.Reader 提供给 json.Decoder。
type frameStream struct {
	ws  *websocket.Conn
	all []byte // 已收到的全部内容
	off int    // 已交给读取方的长度
}

func (f *frameStream) next() error {
	var frame []byte
	if err := websocket.Message.Receive(f.ws, &frame); err != nil {
		return err
	}
	if len(f.all)+len(frame) > MaxMessageBytes {
		return websocket.ErrFrameTooLarge
	}
	f.all = append(f.all, frame...)
	return nil
}

func (f *frameStream) Read(p []byte) (int, error) {
	for f.off == len(f.all) {
		if err := f.next(); err != nil {
			return 0, err
		}
	}
	n := copy(p, f.all[f.off:])
	f.off += n
	return n, nil
}

func (c *connState) sendJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("browser: 连接已关闭")
	}
	_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return websocket.Message.Send(c.ws, string(b))
}

func (c *connState) sendAuthError(msg string) {
	_ = c.sendJSON(authErrorMessage{Type: "auth_error", Message: msg})
}

// shutdown 关闭连接：发送 close 帧（已认证时）并关闭底层连接，取消连接上下文。可重复调用。
func (c *connState) shutdown(sendClose bool) {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.writeMu.Lock()
	if (sendClose || c.notifyClose.Load()) && c.authDone {
		_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		b, _ := json.Marshal(closeFrame{Type: "close"})
		_ = websocket.Message.Send(c.ws, string(b))
	}
	_ = c.ws.Close()
	c.writeMu.Unlock()
	c.cancel()
}

// serveConn 处理一条 WSS 连接：认证 → 读循环 → 清理（断线/停止/过期即清理在途请求与域级授权）。
func (b *Bridge) serveConn(ws *websocket.Conn) {
	ws.MaxPayloadBytes = MaxMessageBytes
	ctx, cancel := context.WithCancel(b.ctx)
	c := &connState{bridge: b, ws: ws, ctx: ctx, cancel: cancel}
	defer func() {
		c.shutdown(false)
		b.cleanupConn(c)
	}()

	// 认证阶段：必须在 AuthTimeout 内发送合法 auth 消息；否则 fail-closed 关闭。
	_ = ws.SetReadDeadline(time.Now().Add(b.opts.AuthTimeout))
	raw, err := readWSMessage(ws)
	if err != nil {
		if errors.Is(err, websocket.ErrFrameTooLarge) {
			c.sendAuthError("认证消息超过 4MB 上限")
		}
		return
	}
	sessionID := strings.TrimSpace(ws.Request().URL.Query().Get("session"))
	var (
		sess *session
		aerr *Error
	)
	if sessionID == "" && b.opts.Devices != nil {
		// 长期配对设备（ADR-191）：首帧 pair（凭连接码配对）或 auth{deviceToken}。
		sess, aerr = b.authDevice(c, raw)
	} else {
		sess, aerr = b.verifyAuth(sessionID, raw)
	}
	if aerr != nil {
		c.sendAuthError(aerr.Message)
		return
	}
	blocked, replaced, aerr := b.attachConn(c, sess)
	if aerr != nil {
		c.sendAuthError(aerr.Message)
		return
	}
	if replaced != nil {
		// 旧连接被新连接替换：通知旧扩展关闭（扩展收到 close 后不会自动重连），其后其读循环退出。
		replaced.shutdown(true)
	}
	c.authDone = true
	if err := c.sendJSON(authOKMessage{Type: "auth_ok", Protocol: ProtocolVersion, BlockedHosts: blocked, AssistantName: brand.AssistantName, Features: bridgeFeatures}); err != nil {
		return
	}
	b.kickPresence()

	// 服务端应用层心跳（可选）：扩展收到 ping 回 pong；扩展自己的 ping 是单向心跳，见 handleMessage。
	if b.opts.PingInterval > 0 {
		run.Go(ctx, "browser-ping", func(ctx context.Context) error {
			ticker := time.NewTicker(b.opts.PingInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
					if err := c.sendJSON(pingMessage{Type: "ping", At: time.Now().UnixMilli()}); err != nil {
						c.shutdown(false)
						return nil
					}
				}
			}
		}, func(name string, err error) {
			b.logger.Error("浏览器桥心跳协程异常", "name", name, "error", err)
		})
	}

	// 读循环：每条入站消息都受 4MB 上限与空闲超时约束；非法消息 fail-closed。
	for {
		_ = ws.SetReadDeadline(time.Now().Add(b.opts.IdleTimeout))
		raw, err := readWSMessage(ws)
		if err != nil {
			if errors.Is(err, websocket.ErrFrameTooLarge) {
				b.protocolViolation(c, "入站消息超过 4MB 上限")
			}
			return
		}
		if !b.handleMessage(c, raw) {
			return
		}
	}
}

// verifyAuth 校验首条 auth 消息（协议版本、会话、令牌哈希）与会话状态。
func (b *Bridge) verifyAuth(sessionID string, raw []byte) (*session, *Error) {
	if !utf8.Valid(raw) {
		return nil, &Error{Code: CodeInvalidMessage, Message: "认证消息不是合法 UTF-8"}
	}
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &Error{Code: CodeInvalidMessage, Message: "认证消息不是合法 JSON"}
	}
	if env.Type != "auth" {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "未认证：首条消息必须是 auth"}
	}
	var msg struct {
		Protocol int    `json:"protocol"`
		Token    string `json:"token"`
		Version  string `json:"version"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, &Error{Code: CodeInvalidMessage, Message: "认证消息格式非法"}
	}
	if msg.Protocol != ProtocolVersion {
		return nil, &Error{Code: CodeInvalidMessage, Message: "协议版本不匹配（只支持 protocol=1）"}
	}
	if !b.Enabled() {
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	if sessionID == "" {
		return nil, &Error{Code: CodeSessionNotFound, Message: "缺少会话参数"}
	}
	if msg.Token == "" {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "缺少接入令牌"}
	}
	b.mu.Lock()
	s := b.sessions[sessionID]
	if s == nil {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionNotFound, Message: "会话不存在或已过期"}
	}
	if s.closed {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionClosed, Message: "会话已关闭"}
	}
	if !time.Now().Before(s.expiresAt) {
		c := b.removeSessionLocked(s, CodeSessionExpired, "浏览器会话已过期")
		b.mu.Unlock()
		if c != nil {
			c.shutdown(true)
		}
		return nil, &Error{Code: CodeSessionExpired, Message: "会话已过期"}
	}
	ok := verifyTokenHash(msg.Token, s.tokenHash)
	b.mu.Unlock()
	if !ok {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "接入令牌无效"}
	}
	return s, nil
}

// attachConn 把已认证连接绑定到会话；若会话已有连接，按「重连视为新会话」替换旧连接并清空旧授权/在途请求。
// 返回会话的站点黑名单快照与（可能存在的）被替换旧连接；旧连接由调用方在解锁后关闭。
func (b *Bridge) attachConn(c *connState, s *session) (blocked []string, old *connState, aerr *Error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, nil, &Error{Code: CodeSessionClosed, Message: "浏览器桥已关闭"}
	}
	if b.sessions[s.id] != s || s.closed {
		return nil, nil, &Error{Code: CodeSessionClosed, Message: "会话已关闭"}
	}
	if !time.Now().Before(s.expiresAt) {
		if oldc := b.removeSessionLocked(s, CodeSessionExpired, "浏览器会话已过期"); oldc != nil {
			old = oldc
		}
		return nil, old, &Error{Code: CodeSessionExpired, Message: "会话已过期"}
	}
	blocked = append([]string{}, s.blockedHosts...)
	if s.conn != nil {
		old = s.conn
		b.detachLocked(s, old, CodeSessionClosed, "连接已被新的连接替换")
	}
	s.conn = c
	s.connGen++
	if s.deviceID == uuid.Nil {
		s.connectedAt = time.Now()
	}
	c.session = s
	c.authDone = true
	return blocked, old, nil
}

// cleanupConn 在连接读循环退出时清理：若仍是当前连接，则清空域级授权并让在途请求失败（会话保留至 TTL）。
func (b *Bridge) cleanupConn(c *connState) {
	b.mu.Lock()
	s := c.session
	var deviceID uuid.UUID
	var version string
	if s != nil && s.conn == c {
		b.detachLocked(s, c, CodeSessionClosed, "浏览器连接已断开")
		if s.deviceID != uuid.Nil {
			// 设备会话只随连接存在：断开即删除（重连建新会话），并记录最近在线时间。
			deviceID, version = s.deviceID, s.extVersion
			s.closed = true
			if b.sessions[s.id] == s {
				delete(b.sessions, s.id)
			}
		}
	}
	b.mu.Unlock()
	b.kickPresence()
	b.touchDeviceOnDisconnect(deviceID, version)
}

// currentSessionLocked 返回连接当前绑定的有效会话；已被替换/吊销/关闭时返回 nil。调用方须持有 Bridge.mu。
func (b *Bridge) currentSessionLocked(c *connState) *session {
	s := c.session
	if s == nil || s.conn != c || s.closed {
		return nil
	}
	return s
}

// protocolViolation 对非法消息/协议违规 fail-closed：吊销会话、让在途请求失败（已归因的请求保留其错误）、关闭连接。
func (b *Bridge) protocolViolation(c *connState, msg string) bool {
	b.logger.Warn("浏览器桥协议违规，吊销会话并断开连接", "reason", msg)
	b.mu.Lock()
	var target *connState
	if s := c.session; s != nil && s.conn == c && !s.closed {
		target = b.removeSessionLocked(s, CodeSessionClosed, "协议错误："+msg)
	}
	b.mu.Unlock()
	if target != nil {
		target.shutdown(true)
	} else {
		c.shutdown(true)
	}
	return false
}

// handleMessage 分派认证后的入站消息；返回 false 表示读循环应结束。
func (b *Bridge) handleMessage(c *connState, raw []byte) bool {
	if !utf8.Valid(raw) {
		return b.protocolViolation(c, "消息不是合法 UTF-8")
	}
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Type == "" {
		// 只记录长度与首尾字符（不记内容，可能含页面文字）便于排查：如大消息被分帧时只收到一段（ADR-499）。
		first, last := "", ""
		if len(raw) > 0 {
			first, last = string(raw[0]), string(raw[len(raw)-1])
		}
		b.logger.Warn("浏览器插件消息无法解析", "bytes", len(raw), "first", first, "last", last)
		return b.protocolViolation(c, "消息结构非法")
	}
	switch env.Type {
	case "ping":
		// 扩展的应用层心跳是单向的（扩展未处理服务端 pong，回 pong 会被它当作未知指令报错）；
		// 这里只把收到 ping 视为活跃，不回复 pong。服务端主动 ping 的回应走 "pong" 分支。
		return true
	case "pong":
		return true
	case "ready":
		return b.handleReady(c, raw)
	case "activity":
		return b.handleActivity(c, raw)
	case "result":
		return b.handleResult(c, raw)
	case "error":
		return b.handleExtensionError(c, raw)
	case "confirm_request":
		return b.handleConfirmRequest(c, raw)
	case "tabsResult", "tabOpened", "pageActionResult":
		return b.handleSimpleReply(c, raw, env.Type)
	case "user_stop":
		return b.handleUserStop(c, raw)
	case "close":
		// 扩展主动关闭：按普通断开清理（清空授权与在途请求，保留会话至 TTL，可重新认证）。
		c.shutdown(false)
		return false
	case "auth":
		return b.protocolViolation(c, "重复的 auth 消息")
	default:
		return b.protocolViolation(c, "未知的消息类型: "+env.Type)
	}
}

func (b *Bridge) handleReady(c *connState, raw []byte) bool {
	var msg readyInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "ready 消息格式非法")
	}
	if msg.Protocol != ProtocolVersion {
		return b.protocolViolation(c, "ready 协议版本不匹配")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.currentSessionLocked(c)
	if s == nil {
		return false
	}
	c.ready = true
	c.peerVersion = truncateText(msg.Version, 32)
	c.activeTab = msg.ActiveTab
	if s.deviceID != uuid.Nil && c.peerVersion != "" {
		s.extVersion = c.peerVersion
	}
	return true
}

func (b *Bridge) handleActivity(c *connState, raw []byte) bool {
	var msg activityInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "activity 消息格式非法")
	}
	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return false
	}
	req := s.requests[msg.RequestID]
	if req == nil {
		b.mu.Unlock()
		return b.protocolViolation(c, "activity 对应的 requestId 不存在")
	}
	fail := func(code, text, pageURL string) bool {
		b.completeRequestLocked(s, req, reqOutcome{err: &Error{Code: code, Message: text, URL: pageURL, TabID: msg.TabID, ScriptSHA256: req.scriptSHA}})
		b.mu.Unlock()
		return b.protocolViolation(c, text)
	}
	if msg.Phase != "start" {
		return fail(CodeInvalidMessage, "activity.phase 非法", "")
	}
	if msg.TabID != req.tabID {
		return fail(CodeInvalidMessage, "activity.tabId 与请求不一致", "")
	}
	if msg.ScriptSHA256 != req.scriptSHA {
		return fail(CodeInvalidMessage, "activity.scriptSha256 与平台保存的脚本不一致", "")
	}
	if req.startSeen {
		return fail(CodeInvalidMessage, "重复的 activity 消息", "")
	}
	pageURL := strings.TrimSpace(msg.URL)
	if OriginOf(pageURL) != req.expectedOrigin || !IsAllowedPageURL(pageURL, s.blockedHosts) {
		return fail(CodeOriginMismatch, "扩展上报的页面来源与授权来源不一致", pageURL)
	}
	req.startSeen = true
	req.startURL = pageURL
	req.startTitle = msg.Title
	req.startAt = time.Now()
	b.mu.Unlock()
	return true
}

func (b *Bridge) handleResult(c *connState, raw []byte) bool {
	var msg resultInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "result 消息格式非法")
	}
	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return false
	}
	req := s.requests[msg.RequestID]
	if req == nil {
		b.mu.Unlock()
		return b.protocolViolation(c, "result 对应的 requestId 不存在")
	}
	fail := func(code, text, pageURL string) bool {
		b.completeRequestLocked(s, req, reqOutcome{err: &Error{Code: code, Message: text, URL: pageURL, TabID: msg.TabID, ScriptSHA256: req.scriptSHA}})
		b.mu.Unlock()
		return b.protocolViolation(c, text)
	}
	if msg.OK == nil || !*msg.OK {
		return fail(CodeInvalidMessage, "result.ok 必须为 true（错误请用 error 消息）", "")
	}
	if msg.TabID != req.tabID {
		return fail(CodeInvalidMessage, "result.tabId 与请求不一致", "")
	}
	if msg.ScriptSHA256 != req.scriptSHA {
		return fail(CodeInvalidMessage, "result.scriptSha256 与平台保存的脚本不一致", "")
	}
	pageURL := strings.TrimSpace(msg.URL)
	if OriginOf(pageURL) != req.expectedOrigin || !IsAllowedPageURL(pageURL, s.blockedHosts) {
		return fail(CodeOriginMismatch, "扩展上报的执行 URL 来源与授权来源不一致", pageURL)
	}
	value := msg.Value
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	b.completeRequestLocked(s, req, reqOutcome{result: &resultOutcome{
		Value: value, TypeName: msg.TypeName, URL: pageURL, Title: msg.Title, TabID: msg.TabID, At: time.Now(),
	}})
	b.mu.Unlock()
	return true
}

func (b *Bridge) handleExtensionError(c *connState, raw []byte) bool {
	var msg errorInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "error 消息格式非法")
	}
	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return false
	}
	if sr := s.takeSimpleLocked(msg.RequestID); sr != nil {
		b.mu.Unlock()
		code := strings.TrimSpace(msg.Code)
		if code == "" {
			code = CodeInternal
		}
		text := msg.Message
		if text == "" {
			text = "浏览器插件返回错误"
		}
		sr.reply <- simpleReply{err: &Error{Code: code, Message: truncateText(text, 500), URL: truncateText(msg.URL, MaxRequestURLBytes)}}
		return true
	}
	req := s.requests[msg.RequestID]
	if req == nil && s.takeAbandonedLocked(msg.RequestID) {
		b.mu.Unlock()
		b.logger.Info("丢弃浏览器插件晚到的错误（平台已放弃该请求）")
		return true
	}
	if req == nil {
		b.mu.Unlock()
		return b.protocolViolation(c, "error 对应的 requestId 不存在")
	}
	fail := func(text string) bool {
		b.completeRequestLocked(s, req, reqOutcome{err: &Error{Code: CodeInvalidMessage, Message: text, URL: msg.URL, TabID: msg.TabID, ScriptSHA256: req.scriptSHA}})
		b.mu.Unlock()
		return b.protocolViolation(c, text)
	}
	if msg.TabID != 0 && msg.TabID != req.tabID {
		return fail("error.tabId 与请求不一致")
	}
	if msg.ScriptSHA256 != "" && msg.ScriptSHA256 != req.scriptSHA {
		return fail("error.scriptSha256 与平台保存的脚本不一致")
	}
	code := strings.TrimSpace(msg.Code)
	if code == "" {
		code = CodeEvaluationFailed
	}
	message := msg.Message
	if message == "" {
		message = "浏览器扩展返回错误"
	}
	pageURL := truncateText(strings.TrimSpace(msg.URL), MaxRequestURLBytes)
	b.completeRequestLocked(s, req, reqOutcome{err: &Error{
		Code: code, Message: message, URL: pageURL, TabID: msg.TabID, ScriptSHA256: req.scriptSHA,
	}})
	b.mu.Unlock()
	return true
}

// handleConfirmRequest 处理扩展的逐次确认请求：校验关联字段 → 黑名单/重复/无确认器直接拒绝 → 询问 Confirmer → confirm_result。
// 任何情况下只有用户明确允许才下发 allow=true；重复 approvalId、黑名单 URL、超时、错误、断线/取消一律 allow=false。
func (b *Bridge) handleConfirmRequest(c *connState, raw []byte) bool {
	var msg confirmInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "confirm_request 消息格式非法")
	}
	method := strings.ToUpper(strings.TrimSpace(msg.Method))
	if method == "" || len(method) > 16 {
		return b.protocolViolation(c, "confirm_request.method 非法")
	}
	for _, r := range method {
		if r < 'A' || r > 'Z' {
			return b.protocolViolation(c, "confirm_request.method 非法")
		}
	}
	approvalID, err := ValidateApprovalID(msg.ApprovalID)
	if err != nil {
		return b.protocolViolation(c, "confirm_request.approvalId 非法")
	}
	reqURL := strings.TrimSpace(msg.URL)

	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return false
	}
	req := s.requests[msg.RequestID]
	if req == nil || req.finished {
		// 保护期（ADR-192）：脚本已结束，扩展仍在拦截该标签页的非读请求；按保护记录校验后走残留请求确认。
		if g := s.guards[msg.TabID]; g != nil && g.requestID == msg.RequestID && g.scriptSHA == msg.ScriptSHA256 {
			return b.handleGuardConfirm(c, s, g, approvalID, method, reqURL, msg)
		}
	}
	if req == nil {
		b.mu.Unlock()
		return b.protocolViolation(c, "confirm_request 对应的 requestId 不存在")
	}
	fail := func(text string) bool {
		b.completeRequestLocked(s, req, reqOutcome{err: &Error{Code: CodeInvalidMessage, Message: text, TabID: msg.TabID, ScriptSHA256: req.scriptSHA}})
		b.mu.Unlock()
		return b.protocolViolation(c, text)
	}
	if req.finished {
		return fail("请求已结束，不能再发起确认")
	}
	if msg.TabID != req.tabID {
		return fail("confirm_request.tabId 与请求不一致")
	}
	if msg.ScriptSHA256 != req.scriptSHA {
		return fail("confirm_request.scriptSha256 与平台保存的脚本不一致")
	}
	dup := s.hasApprovalLocked(approvalID)
	if !dup {
		s.rememberApprovalLocked(approvalID)
	}
	blocked := append([]string(nil), s.blockedHosts...)
	script := req.script
	scriptSHA := req.scriptSHA
	reqID := req.requestID
	taskID := req.taskID
	origin := req.expectedOrigin
	sessionID := s.id
	userID := s.userID
	allowedURL := IsAllowedResourceURL(reqURL, blocked)
	needConfirm := !dup && allowedURL && b.opts.Confirmer != nil
	if needConfirm {
		// 在持有锁且确认请求未完成时 Add，保证与 finishEvaluate 里的 Wait 不发生竞态。
		req.confWG.Add(1)
	}
	b.mu.Unlock()

	switch {
	case dup:
		// 同一 approvalId 只允许被决策一次：重复请求一律拒绝，且不再询问用户（不能二次放行）。
		b.finishConfirm(c, req, approvalID, false, "duplicate", method, reqURL, msg.ResourceType, time.Now())
		return true
	case !allowedURL:
		// 黑名单站点/硬禁止协议/非 http(s) 的请求：直接拒绝，绝不询问用户，更不能放行。
		b.finishConfirm(c, req, approvalID, false, "blocked", method, reqURL, msg.ResourceType, time.Now())
		return true
	case b.opts.Confirmer == nil:
		// 未注入确认器：默认拒绝，不能自动放行。
		b.finishConfirm(c, req, approvalID, false, "no_confirmer", method, reqURL, msg.ResourceType, time.Now())
		return true
	}
	creq := ConfirmationRequest{
		Kind: ConfirmNetworkRequest, UserID: userID, TaskID: taskID, SessionID: sessionID, Origin: origin,
		RequestID: reqID, ApprovalID: approvalID, TabID: msg.TabID, Method: method, URL: reqURL,
		ResourceType: msg.ResourceType, Script: script, ScriptSHA256: scriptSHA,
		Deadline: time.Now().Add(b.opts.ConfirmTimeout),
	}
	// 逐次确认在独立协程里询问用户，避免阻塞读循环（脚本仍可能在等待确认之外的路径发消息）。
	run.Go(c.ctx, "browser-confirm-request", func(ctx context.Context) error {
		defer req.confWG.Done()
		b.runNetworkConfirm(ctx, c, s, req, approvalID, method, reqURL, msg.ResourceType, creq)
		return nil
	}, func(name string, err error) {
		b.logger.Error("浏览器逐次确认协程异常", "name", name, "error", err)
	})
	return true
}

// runNetworkConfirm 询问用户并在允许前再次校验会话/连接/请求/策略仍有效，然后下发 confirm_result。
func (b *Bridge) runNetworkConfirm(ctx context.Context, c *connState, s *session, req *requestState, approvalID, method, reqURL, resourceType string, creq ConfirmationRequest) {
	allow, reason := b.askConfirmer(ctx, creq)
	if allow {
		b.mu.Lock()
		sessionOK := !b.closed && !s.closed && b.sessions[s.id] == s && s.conn == c
		reqOK := sessionOK && s.requests[req.requestID] == req && !req.finished
		urlOK := reqOK && IsAllowedResourceURL(reqURL, s.blockedHosts)
		b.mu.Unlock()
		if !urlOK {
			allow = false
			if !reqOK {
				reason = "session_closed"
			} else {
				reason = "blocked"
			}
		}
	}
	b.finishConfirm(c, req, approvalID, allow, reason, method, reqURL, resourceType, time.Now())
}

// finishConfirm 记录确认明细（并入动作审计）、写活动时间线，并在连接仍有效时下发 confirm_result。
func (b *Bridge) finishConfirm(c *connState, req *requestState, approvalID string, allow bool, reason, method, reqURL, resourceType string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	b.mu.Lock()
	s := c.session
	current := s != nil && s.conn == c && !s.closed
	req.confirmations = append(req.confirmations, ConfirmationAudit{
		ApprovalID: approvalID, Method: method, URL: reqURL, ResourceType: resourceType,
		Allow: allow, At: at, Reason: reason,
	})
	var userID uuid.UUID
	var sessionID string
	if s != nil {
		userID = s.userID
		sessionID = s.id
	}
	origin, taskID, scriptSHA, script, tabID := req.expectedOrigin, req.taskID, req.scriptSHA, req.script, req.tabID
	b.mu.Unlock()

	outcome := OutcomeOK
	if !allow {
		outcome = OutcomeDenied
	}
	result := mustMarshalJSON(map[string]any{
		"allow": allow, "method": method, "url": reqURL, "resourceType": resourceType,
		"approvalId": approvalID, "requestId": req.requestID, "reason": reason,
	})
	b.addActivity(ActivityEntry{
		At: at, UserID: userID, SessionID: sessionID, Action: "confirm", URL: reqURL, Origin: origin,
		Result: result, TaskID: taskID, ScriptSummary: summarizeScript(script), ScriptSHA256: scriptSHA,
		Outcome: outcome, TabID: tabID,
	})
	if current {
		if err := c.sendJSON(confirmResultMessage{Type: "confirm_result", ApprovalID: approvalID, Allow: allow}); err != nil {
			c.shutdown(false)
		}
	}
}

// handleGuardConfirm 处理标签页保护期内的残留请求确认（ADR-192）。调用时持有 b.mu，返回前释放。
// 与在途确认同样 fail-closed：重复 approvalId、黑名单 URL、无确认器一律拒绝；允许前再次校验连接与保护记录；
// 每条决策写独立审计（action = guard_request）；审计失败按拒绝处理并断开连接。
func (b *Bridge) handleGuardConfirm(c *connState, s *session, g *tabGuard, approvalID, method, reqURL string, msg confirmInbound) bool {
	dup := s.hasApprovalLocked(approvalID)
	if !dup {
		s.rememberApprovalLocked(approvalID)
	}
	allowedURL := IsAllowedResourceURL(reqURL, s.blockedHosts)
	sessionID := s.id
	userID2 := s.userID
	b.mu.Unlock()
	creq := ConfirmationRequest{
		Kind: ConfirmNetworkRequest, UserID: userID2, TaskID: g.taskID, SessionID: sessionID, Origin: g.origin,
		RequestID: g.requestID, ApprovalID: approvalID, TabID: msg.TabID, Method: method, URL: reqURL,
		ResourceType: msg.ResourceType, Script: g.script, ScriptSHA256: g.scriptSHA,
		Deadline: time.Now().Add(b.opts.ConfirmTimeout), Purpose: g.purpose, AfterScript: true,
	}
	decide := func(ctx context.Context) {
		var allow bool
		var reason string
		switch {
		case dup:
			reason = "duplicate"
		case !allowedURL:
			reason = "blocked"
		case b.opts.Confirmer == nil:
			reason = "no_confirmer"
		default:
			allow, reason = b.askConfirmer(ctx, creq)
		}
		if allow {
			b.mu.Lock()
			ok := !b.closed && !s.closed && b.sessions[s.id] == s && s.conn == c && s.guards[msg.TabID] == g &&
				IsAllowedResourceURL(reqURL, s.blockedHosts)
			b.mu.Unlock()
			if !ok {
				allow, reason = false, "session_closed"
			}
		}
		at := time.Now()
		outcome := OutcomeOK
		if !allow {
			outcome = OutcomeDenied
		}
		result := mustMarshalJSON(map[string]any{
			"allow": allow, "method": method, "url": reqURL, "resourceType": msg.ResourceType,
			"approvalId": approvalID, "requestId": g.requestID, "reason": reason, "afterScript": true,
		})
		rec := AuditRecord{
			Kind: AuditKindAction, Action: "guard_request", Outcome: outcome, At: at, UserID: userID2, TaskID: g.taskID,
			SessionID: sessionID, Origin: g.origin, URL: reqURL, TabID: msg.TabID, RequestID: g.requestID,
			Script: g.script, ScriptSHA256: g.scriptSHA, Result: result,
			Confirmations: []ConfirmationAudit{{ApprovalID: approvalID, Method: method, URL: reqURL, ResourceType: msg.ResourceType, Allow: allow, At: at, Reason: reason}},
		}
		if err := b.opts.Auditor.WriteBrowserAudit(context.WithoutCancel(ctx), rec); err != nil {
			b.logger.Error("写入浏览器保护期请求审计失败", "error", err)
			_ = c.sendJSON(confirmResultMessage{Type: "confirm_result", ApprovalID: approvalID, Allow: false})
			c.shutdown(true)
			return
		}
		b.addActivity(b.activityEntry(rec, result))
		if err := c.sendJSON(confirmResultMessage{Type: "confirm_result", ApprovalID: approvalID, Allow: allow}); err != nil {
			c.shutdown(false)
		}
	}
	if dup || !allowedURL || b.opts.Confirmer == nil {
		decide(c.ctx)
		return true
	}
	run.Go(c.ctx, "browser-guard-confirm", func(ctx context.Context) error {
		decide(ctx)
		return nil
	}, func(name string, err error) {
		b.logger.Error("浏览器保护期确认协程异常", "name", name, "error", err)
	})
	return true
}
