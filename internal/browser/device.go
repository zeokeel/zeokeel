package browser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// 长期设备配对、连接列表、全局开关与简单请求（ADR-191、193、194）。
//
// 配对：员工在 /me/browser 生成连接码（StartPairing，内存态、一次性、10 分钟）；插件经员工确认后连
// /browser/bridge（不带 session 参数）并发送 pair 首帧，平台经 DeviceStore 建设备、回 paired（设备令牌只返回一次，
// 平台只存 SHA-256），随后按普通会话 auth_ok。之后每次连接首帧 auth{deviceToken}。
// 设备会话只在连接期间存在：断开即删除（域级授权、保护记录随之失效），重连建新会话。

const (
	defaultPairingTTL     = 10 * time.Minute
	deviceSessionLifetime = 100 * 365 * 24 * time.Hour // 设备会话不按 TTL 过期，只随连接存在
	simpleRequestTimeout  = 25 * time.Second
	maxDeviceNameRunes    = 80
	pairingAlphabet       = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // 去掉易混的 I、L、O、0、1
	maxListedTabs         = 100
)

// ErrDeviceNotFound 表示设备令牌未登记、设备已移除或已失效。
var ErrDeviceNotFound = errors.New("browser: 设备不存在或已移除")

// ErrDisabled 表示管理员已关闭浏览器连接（browser.enabled=false）。
var ErrDisabled = errors.New("browser: 管理员已关闭浏览器连接功能")

// CodeDisabled 是浏览器连接被管理员关闭时的错误码。
const CodeDisabled = "browser_disabled"

// DeviceStore 持久化长期配对设备（平台库 platform.browser_device，由 cmd/zeokeel 注入平台实现）。
type DeviceStore interface {
	// CreateDevice 登记新设备（只保存令牌哈希）；Replaces 非零且属于同一用户时一并移除旧设备。
	CreateDevice(ctx context.Context, reg DeviceRegistration) (Device, error)
	// LookupDevice 按令牌哈希查找有效设备；不存在/已移除/长期未连接失效时返回 ErrDeviceNotFound。
	LookupDevice(ctx context.Context, tokenHash [32]byte) (Device, error)
	// TouchDevice 记录设备最近在线时间与插件版本。
	TouchDevice(ctx context.Context, deviceID uuid.UUID, at time.Time, extVersion string) error
}

// DeviceRegistration 是配对成功时登记设备的参数。
type DeviceRegistration struct {
	UserID     uuid.UUID
	Name       string
	Browser    string // chrome | edge
	ExtVersion string
	TokenHash  [32]byte
	Replaces   uuid.UUID
}

// Device 是一台已配对的浏览器。
type Device struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	UserName string
	Name     string
	Browser  string
}

// PairingInfo 是 StartPairing 的结果。
type PairingInfo struct {
	Code      string
	ExpiresAt time.Time
	BridgeURL string
}

type pairing struct {
	code      string
	userID    uuid.UUID
	expiresAt time.Time
}

// Connection 是一条在线的插件连接（设备会话或一次性令牌会话）。
type Connection struct {
	SessionID   string
	UserID      uuid.UUID
	DeviceID    uuid.UUID // 一次性令牌会话为零
	DeviceName  string
	Browser     string
	ExtVersion  string
	ConnectedAt time.Time
}

// TabInfo 是员工浏览器中的一个网页标签。
type TabInfo struct {
	TabID  int    `json:"tabId"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active,omitempty"`
}

// OpenTabRequest 是在员工浏览器中打开新标签页的参数。
type OpenTabRequest struct {
	UserID    uuid.UUID
	SessionID string
	URL       string
	TaskID    string
}

type simpleRequest struct {
	kind  string // listTabs | openTab | pageAction
	reply chan simpleReply
}

type simpleReply struct {
	raw json.RawMessage
	err *Error
}

// ---------------------------------------------------------------------------
// 全局开关
// ---------------------------------------------------------------------------

// SetEnabled 打开/关闭浏览器连接（ADR-194）。关闭时立即断开全部连接、作废连接码，之后拒绝认证、配对与动作。
func (b *Bridge) SetEnabled(enabled bool) {
	b.mu.Lock()
	b.disabled = !enabled
	var conns []*connState
	if !enabled {
		b.pairings = make(map[string]*pairing)
		for id, s := range b.sessions {
			if c := b.removeSessionLocked(s, CodeDisabled, "管理员已关闭浏览器连接功能"); c != nil {
				conns = append(conns, c)
			}
			delete(b.sessions, id)
		}
	}
	b.mu.Unlock()
	for _, c := range conns {
		c.shutdown(true)
	}
	if !enabled && b.opts.Pairings != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := b.opts.Pairings.ClearPairings(ctx); err != nil {
			b.logger.Warn("清空共享连接码失败", "error", err)
		}
		cancel()
	}
	b.kickPresence()
}

// Enabled 报告浏览器连接是否开启。
func (b *Bridge) Enabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.disabled
}

// withPlatformHost 返回并入平台自身主机后的黑名单副本（ADR-193）。
func (b *Bridge) withPlatformHost(hosts []string) []string {
	out := append([]string{}, hosts...)
	if b.opts.PlatformHost == "" {
		return out
	}
	for _, h := range out {
		if h == b.opts.PlatformHost {
			return out
		}
	}
	return append(out, b.opts.PlatformHost)
}

// ---------------------------------------------------------------------------
// 配对
// ---------------------------------------------------------------------------

// StartPairing 为用户生成一次性连接码（新码作废该用户的旧码）。
func (b *Bridge) StartPairing(ctx context.Context, userID uuid.UUID) (PairingInfo, error) {
	if userID == uuid.Nil {
		return PairingInfo{}, errors.New("browser: 缺少用户")
	}
	if b.opts.Devices == nil {
		return PairingInfo{}, errors.New("browser: 未启用设备配对")
	}
	code, err := newPairingCode()
	if err != nil {
		return PairingInfo{}, fmt.Errorf("browser: 生成连接码失败: %w", err)
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return PairingInfo{}, errors.New("browser: 浏览器桥已关闭")
	}
	if b.disabled {
		return PairingInfo{}, ErrDisabled
	}
	for k, p := range b.pairings {
		if p.userID == userID || !now.Before(p.expiresAt) {
			delete(b.pairings, k)
		}
	}
	p := &pairing{code: code, userID: userID, expiresAt: now.Add(b.opts.PairingTTL)}
	if b.opts.Pairings != nil {
		// 多实例（ADR-294）：连接码只以哈希写入共享存储，任一实例都能兑换。
		if err := b.opts.Pairings.SavePairing(ctx, sha256.Sum256([]byte(code)), userID, p.expiresAt); err != nil {
			return PairingInfo{}, fmt.Errorf("browser: 保存连接码失败: %w", err)
		}
	} else {
		b.pairings[code] = p
	}
	return PairingInfo{Code: formatPairingCode(code), ExpiresAt: p.expiresAt, BridgeURL: b.connectBase}, nil
}

func newPairingCode() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, 8)
	for i, v := range buf {
		out[i] = pairingAlphabet[int(v)%len(pairingAlphabet)]
	}
	return string(out), nil
}

func formatPairingCode(code string) string { return code[:4] + "-" + code[4:] }

// normalizePairingCode 去掉空白与连字符并转大写（员工手抄时容错）。
func normalizePairingCode(raw string) string {
	var sb strings.Builder
	for _, r := range strings.ToUpper(raw) {
		if r == '-' || r == ' ' {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// takePairing 取出并作废一个有效连接码（共享存储优先，ADR-294）。
func (b *Bridge) takePairing(ctx context.Context, raw string) (*pairing, *Error) {
	code := normalizePairingCode(raw)
	if !b.Enabled() {
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	if b.opts.Pairings != nil {
		user, exp, err := b.opts.Pairings.TakePairing(ctx, sha256.Sum256([]byte(code)))
		if errors.Is(err, ErrPairingNotFound) {
			return nil, &Error{Code: CodeNotAuthenticated, Message: "连接码无效或已被使用，请在平台「我的浏览器」页面重新生成"}
		}
		if err != nil {
			b.logger.Error("读取连接码失败", "error", err)
			return nil, &Error{Code: CodeInternal, Message: "平台暂时无法验证连接码，请稍后重试"}
		}
		if !time.Now().Before(exp) {
			return nil, &Error{Code: CodeNotAuthenticated, Message: "连接码已过期，请在平台「我的浏览器」页面重新生成"}
		}
		return &pairing{code: code, userID: user, expiresAt: exp}, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled {
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	p := b.pairings[code]
	if p == nil {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "连接码无效或已被使用，请在平台「我的浏览器」页面重新生成"}
	}
	delete(b.pairings, code)
	if !time.Now().Before(p.expiresAt) {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "连接码已过期，请在平台「我的浏览器」页面重新生成"}
	}
	return p, nil
}

type deviceMeta struct {
	Name    string `json:"name"`
	Browser string `json:"browser"`
	Version string `json:"version"`
}

func cleanDeviceMeta(m deviceMeta) deviceMeta {
	clean := func(s string, n int) string {
		s = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, strings.TrimSpace(s))
		if utf8.RuneCountInString(s) > n {
			s = string([]rune(s)[:n])
		}
		return s
	}
	m.Browser = strings.ToLower(clean(m.Browser, 16))
	if m.Browser != "edge" {
		m.Browser = "chrome"
	}
	m.Name = clean(m.Name, maxDeviceNameRunes)
	if m.Name == "" {
		if m.Browser == "edge" {
			m.Name = "Edge"
		} else {
			m.Name = "Chrome"
		}
	}
	m.Version = clean(m.Version, 32)
	return m
}

// authDevice 处理不带 session 参数的首帧：pair（配对并下发设备令牌）或 auth{deviceToken}。
// 成功时返回已登记到会话表的新设备会话（尚未绑定连接）。
func (b *Bridge) authDevice(c *connState, raw []byte) (*session, *Error) {
	if !utf8.Valid(raw) {
		return nil, &Error{Code: CodeInvalidMessage, Message: "认证消息不是合法 UTF-8"}
	}
	var msg struct {
		Type        string     `json:"type"`
		Protocol    int        `json:"protocol"`
		Code        string     `json:"code"`
		Device      deviceMeta `json:"device"`
		Replaces    string     `json:"replaces"`
		DeviceToken string     `json:"deviceToken"`
		Version     string     `json:"version"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, &Error{Code: CodeInvalidMessage, Message: "认证消息格式非法"}
	}
	if msg.Type != "pair" && msg.Type != "auth" {
		return nil, &Error{Code: CodeNotAuthenticated, Message: "未认证：首条消息必须是 auth 或 pair"}
	}
	if msg.Protocol != ProtocolVersion {
		return nil, &Error{Code: CodeInvalidMessage, Message: "协议版本不匹配（只支持 protocol=1）"}
	}
	if !b.Enabled() {
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	if b.opts.Devices == nil {
		return nil, &Error{Code: CodeSessionNotFound, Message: "缺少会话参数"}
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	var dev Device
	var meta deviceMeta
	if msg.Type == "pair" {
		p, perr := b.takePairing(ctx, msg.Code)
		if perr != nil {
			return nil, perr
		}
		meta = cleanDeviceMeta(msg.Device)
		token, err := newDeviceToken()
		if err != nil {
			return nil, &Error{Code: CodeInternal, Message: "生成设备令牌失败"}
		}
		reg := DeviceRegistration{UserID: p.userID, Name: meta.Name, Browser: meta.Browser, ExtVersion: meta.Version,
			TokenHash: sha256.Sum256([]byte(token))}
		if id, err := uuid.Parse(strings.TrimSpace(msg.Replaces)); err == nil {
			reg.Replaces = id
		}
		dev, err = b.opts.Devices.CreateDevice(ctx, reg)
		if err != nil {
			b.logger.Error("登记浏览器设备失败", "error", err)
			return nil, &Error{Code: CodeInternal, Message: "登记浏览器设备失败，请稍后重试"}
		}
		if reg.Replaces != uuid.Nil {
			b.disconnectDevice(reg.Replaces, p.userID) // 只断开本人的旧设备：replaces 来自扩展，不可信（ADR-523）
		}
		if err := c.sendJSON(map[string]any{"type": "paired", "deviceId": dev.ID.String(), "deviceToken": token, "userName": dev.UserName}); err != nil {
			return nil, &Error{Code: CodeSessionClosed, Message: "连接已断开"}
		}
	} else {
		if msg.DeviceToken == "" {
			return nil, &Error{Code: CodeNotAuthenticated, Message: "缺少设备令牌"}
		}
		d, err := b.opts.Devices.LookupDevice(ctx, sha256.Sum256([]byte(msg.DeviceToken)))
		if err != nil {
			if errors.Is(err, ErrDeviceNotFound) {
				return nil, &Error{Code: CodeNotAuthenticated, Message: "这台浏览器的连接已被移除或失效，请在平台「我的浏览器」页面重新连接"}
			}
			b.logger.Error("查询浏览器设备失败", "error", err)
			return nil, &Error{Code: CodeInternal, Message: "平台暂时无法验证这台浏览器，请稍后重试"}
		}
		dev = d
		meta = deviceMeta{Name: d.Name, Browser: d.Browser, Version: cleanDeviceMeta(deviceMeta{Version: msg.Version}).Version}
	}
	if err := b.opts.Devices.TouchDevice(ctx, dev.ID, time.Now(), meta.Version); err != nil {
		b.logger.Warn("记录浏览器设备在线时间失败", "error", err)
	}
	return b.newDeviceSession(dev, meta)
}

func newDeviceToken() (string, error) {
	t, err := newToken()
	if err != nil {
		return "", err
	}
	return "zbd_" + strings.TrimPrefix(t, "zbt_"), nil
}

// newDeviceSession 为设备连接创建会话；同一设备已有会话时替换（旧连接由 attachConn 之前关闭）。
func (b *Bridge) newDeviceSession(dev Device, meta deviceMeta) (*session, *Error) {
	id, err := newSessionID()
	if err != nil {
		return nil, &Error{Code: CodeInternal, Message: "生成会话失败"}
	}
	now := time.Now()
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionClosed, Message: "浏览器桥已关闭"}
	}
	if b.disabled {
		b.mu.Unlock()
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	blocked := b.opts.BlockedHosts
	if blocked == nil {
		b.mu.Unlock()
		return nil, &Error{Code: CodeInternal, Message: "平台尚未加载站点策略，请稍后重试"}
	}
	var old []*connState
	for sid, s := range b.sessions {
		if s.deviceID == dev.ID {
			if c := b.removeSessionLocked(s, CodeSessionClosed, "这台浏览器已在别处重新连接"); c != nil {
				old = append(old, c)
			}
			delete(b.sessions, sid)
		}
	}
	s := &session{
		id: id, userID: dev.UserID, expiresAt: now.Add(deviceSessionLifetime), createdAt: now,
		blockedHosts: b.withPlatformHost(blocked),
		grants:       make(map[string]time.Time), tabBusy: make(map[int]string),
		requests: make(map[string]*requestState), seenRequests: make(map[string]struct{}), approvals: make(map[string]struct{}),
		deviceID: dev.ID, deviceName: meta.Name, browserName: meta.Browser, extVersion: meta.Version, connectedAt: now,
	}
	b.sessions[id] = s
	b.mu.Unlock()
	for _, c := range old {
		c.shutdown(true)
	}
	return s, nil
}

// DisconnectDevice 断开某设备的全部连接（设备被移除时调用），返回断开数量。
func (b *Bridge) DisconnectDevice(deviceID uuid.UUID) int {
	return b.disconnectDevice(deviceID, uuid.Nil)
}

// disconnectDevice 断开设备的连接；owner 非零时只断开属于该用户的会话。
func (b *Bridge) disconnectDevice(deviceID, owner uuid.UUID) int {
	if deviceID == uuid.Nil {
		return 0
	}
	b.mu.Lock()
	var conns []*connState
	n := 0
	for id, s := range b.sessions {
		if s.deviceID != deviceID || s.closed || (owner != uuid.Nil && s.userID != owner) {
			continue
		}
		if c := b.removeSessionLocked(s, CodeSessionClosed, "这台浏览器的连接已被移除"); c != nil {
			conns = append(conns, c)
		}
		delete(b.sessions, id)
		n++
	}
	b.mu.Unlock()
	for _, c := range conns {
		c.shutdown(true)
	}
	return n
}

// touchDeviceAsync 在设备断开后记录最近在线时间（不阻塞读循环清理）。
func (b *Bridge) touchDeviceOnDisconnect(deviceID uuid.UUID, version string) {
	if b.opts.Devices == nil || deviceID == uuid.Nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.opts.Devices.TouchDevice(ctx, deviceID, time.Now(), version); err != nil {
		b.logger.Warn("记录浏览器设备离线时间失败", "error", err)
	}
}

// ---------------------------------------------------------------------------
// 连接列表
// ---------------------------------------------------------------------------

// Connections 返回在线连接（userID 为零时返回全员），按连接时间倒序。
func (b *Bridge) Connections(userID uuid.UUID) []Connection {
	b.mu.Lock()
	out := make([]Connection, 0)
	for _, s := range b.sessions {
		if s.closed || s.conn == nil || (userID != uuid.Nil && s.userID != userID) {
			continue
		}
		at := s.connectedAt
		if at.IsZero() {
			at = s.createdAt
		}
		name, br := s.deviceName, s.browserName
		if s.deviceID == uuid.Nil {
			name = "临时连接"
			ver := s.conn.peerVersion
			out = append(out, Connection{SessionID: s.id, UserID: s.userID, DeviceName: name, Browser: "chrome", ExtVersion: ver, ConnectedAt: at})
			continue
		}
		out = append(out, Connection{SessionID: s.id, UserID: s.userID, DeviceID: s.deviceID, DeviceName: name, Browser: br,
			ExtVersion: s.extVersion, ConnectedAt: at})
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectedAt.After(out[j].ConnectedAt) })
	return out
}

// ActiveConnection 返回用户最近建立的在线连接（Agent 浏览器工具使用，ADR-193）。
func (b *Bridge) ActiveConnection(userID uuid.UUID) (Connection, bool) {
	if !b.Enabled() {
		return Connection{}, false
	}
	cs := b.Connections(userID)
	if len(cs) == 0 {
		return Connection{}, false
	}
	return cs[0], true
}

// ---------------------------------------------------------------------------
// 简单请求：listTabs / openTab
// ---------------------------------------------------------------------------

// ownedConnLocked 校验会话归属与连接状态；调用方须持有 b.mu。
func (b *Bridge) ownedConnLocked(userID uuid.UUID, sessionID string) (*session, *connState, *Error) {
	if b.closed {
		return nil, nil, &Error{Code: CodeSessionClosed, Message: "浏览器桥已关闭"}
	}
	if b.disabled {
		return nil, nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	s := b.sessions[sessionID]
	if s == nil || s.closed {
		return nil, nil, &Error{Code: CodeSessionNotFound, Message: "浏览器会话不存在或已过期"}
	}
	if s.userID != userID {
		return nil, nil, &Error{Code: CodeForbidden, Message: "只有会话所有者可以操作该浏览器会话"}
	}
	if s.conn == nil {
		return nil, nil, &Error{Code: CodeNotConnected, Message: "浏览器插件尚未连接或连接已断开"}
	}
	return s, s.conn, nil
}

func (b *Bridge) simpleCall(ctx context.Context, userID uuid.UUID, sessionID, kind string, frame map[string]any) (json.RawMessage, *session, error) {
	reqID, err := newRequestID()
	if err != nil {
		return nil, nil, &Error{Code: CodeInternal, Message: "生成 requestId 失败", Err: err}
	}
	return b.simpleCallID(ctx, userID, sessionID, kind, reqID, frame, simpleRequestTimeout)
}

// simpleCallID 以指定 requestId 与超时下发简单请求并等待对应的结果帧。
func (b *Bridge) simpleCallID(ctx context.Context, userID uuid.UUID, sessionID, kind, reqID string, frame map[string]any, timeout time.Duration) (json.RawMessage, *session, error) {
	sr := &simpleRequest{kind: kind, reply: make(chan simpleReply, 1)}
	b.mu.Lock()
	s, c, aerr := b.ownedConnLocked(userID, sessionID)
	if aerr != nil {
		b.mu.Unlock()
		return nil, nil, aerr
	}
	if s.simple == nil {
		s.simple = make(map[string]*simpleRequest)
	}
	s.simple[reqID] = sr
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if s.simple[reqID] == sr {
			delete(s.simple, reqID)
			s.abandonLocked(reqID, time.Now())
		}
		b.mu.Unlock()
	}()
	frame["type"] = kind
	frame["requestId"] = reqID
	if err := c.sendJSON(frame); err != nil {
		c.shutdown(false)
		return nil, s, &Error{Code: CodeSessionClosed, Message: "向浏览器插件发送指令失败", Err: err}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-sr.reply:
		if r.err != nil {
			return nil, s, r.err
		}
		return r.raw, s, nil
	case <-ctx.Done():
		return nil, s, &Error{Code: CodeCancelled, Message: "调用方已取消"}
	case <-timer.C:
		return nil, s, &Error{Code: CodeTimeout, Message: "浏览器插件未在时限内响应"}
	}
}

// ListTabs 列出员工浏览器中打开的网页（只含 http/https 且不在黑名单、非平台自身的标签页）。
func (b *Bridge) ListTabs(ctx context.Context, userID uuid.UUID, sessionID string) ([]TabInfo, error) {
	raw, s, err := b.simpleCall(ctx, userID, sessionID, "listTabs", map[string]any{})
	if err != nil {
		return nil, err
	}
	var msg struct {
		Tabs []TabInfo `json:"tabs"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, &Error{Code: CodeInvalidMessage, Message: "插件返回的标签页列表格式非法"}
	}
	b.mu.Lock()
	blocked := append([]string(nil), s.blockedHosts...)
	b.mu.Unlock()
	out := make([]TabInfo, 0, len(msg.Tabs))
	for _, t := range msg.Tabs {
		if t.TabID <= 0 || !IsAllowedPageURL(t.URL, blocked) {
			continue
		}
		t.Title = truncateText(t.Title, 300)
		t.URL = truncateText(t.URL, MaxRequestURLBytes)
		out = append(out, t)
		if len(out) >= maxListedTabs {
			break
		}
	}
	b.addActivity(ActivityEntry{At: time.Now(), UserID: userID, SessionID: sessionID, Action: "list_tabs", Outcome: OutcomeOK,
		Result: mustMarshalJSON(map[string]any{"count": len(out)})})
	return out, nil
}

// OpenTab 在员工浏览器中以后台新标签页打开网址（GET 导航），写审计与活动。
func (b *Bridge) OpenTab(ctx context.Context, in OpenTabRequest) (TabInfo, error) {
	u, perr := url.Parse(strings.TrimSpace(in.URL))
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return TabInfo{}, &Error{Code: CodeInvalidRequest, Message: "只能打开 http/https 网址"}
	}
	target := u.String()
	if len(target) > MaxRequestURLBytes {
		return TabInfo{}, &Error{Code: CodeInvalidRequest, Message: "网址过长"}
	}
	if err := validateTaskID(in.TaskID); err != nil {
		return TabInfo{}, &Error{Code: CodeInvalidRequest, Message: err.Error()}
	}
	b.mu.Lock()
	s, _, aerr := b.ownedConnLocked(in.UserID, in.SessionID)
	var blocked []string
	if aerr == nil {
		blocked = append(blocked, s.blockedHosts...)
		if serr := s.stoppedErrLocked(in.TaskID); serr != nil {
			aerr = serr
		} else {
			s.noteTaskLocked(in.TaskID)
		}
	}
	b.mu.Unlock()
	if aerr != nil {
		return TabInfo{}, aerr
	}
	if !IsAllowedPageURL(target, blocked) {
		return TabInfo{}, &Error{Code: CodeSiteForbidden, Message: "该网址在浏览器站点黑名单中（或是平台自身页面），禁止打开", URL: target}
	}
	started := time.Now()
	raw, _, err := b.simpleCall(ctx, in.UserID, in.SessionID, "openTab", map[string]any{"url": target})
	ended := time.Now()
	rec := AuditRecord{Kind: AuditKindAction, Action: "open_tab", At: ended, UserID: in.UserID, TaskID: in.TaskID,
		SessionID: in.SessionID, Origin: OriginOf(target), URL: target, DurationMS: int(ended.Sub(started).Milliseconds())}
	var tab TabInfo
	if err != nil {
		var be *Error
		code := CodeInternal
		if errors.As(err, &be) {
			code = be.Code
		}
		rec.Outcome = auditOutcomeForError(code)
		rec.ErrorCode = code
		rec.ErrorMessage = errorMessageOf(be)
	} else {
		var msg struct {
			Tab TabInfo `json:"tab"`
		}
		if jerr := json.Unmarshal(raw, &msg); jerr != nil || msg.Tab.TabID <= 0 {
			err = &Error{Code: CodeInvalidMessage, Message: "插件返回的标签页格式非法"}
			rec.Outcome, rec.ErrorCode = OutcomeError, CodeInvalidMessage
		} else {
			tab = msg.Tab
			tab.Title = truncateText(tab.Title, 300)
			rec.Outcome = OutcomeOK
			rec.TabID = tab.TabID
			rec.Result = mustMarshalJSON(map[string]any{"tabId": tab.TabID, "url": tab.URL, "title": tab.Title})
		}
	}
	if aerr := b.opts.Auditor.WriteBrowserAudit(ctx, rec); aerr != nil {
		b.logger.Error("写入浏览器打开网页审计失败", "error", aerr)
		return TabInfo{}, &Error{Code: CodeAuditFailed, Message: "写入浏览器动作审计失败", Err: aerr}
	}
	b.addActivity(b.activityEntry(rec, rec.Result))
	if err != nil {
		return TabInfo{}, err
	}
	return tab, nil
}

// handleSimpleReply 把 tabsResult / tabOpened / pageActionResult 帧交给等待者；未知 requestId 视为协议违规。
func (b *Bridge) handleSimpleReply(c *connState, raw []byte, kind string) bool {
	var msg struct {
		RequestID string `json:"requestId"`
		OK        *bool  `json:"ok"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, kind+" 消息格式非法")
	}
	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return false
	}
	sr := s.simple[msg.RequestID]
	want := map[string]string{"tabsResult": "listTabs", "tabOpened": "openTab", "pageActionResult": "pageAction"}[kind]
	if sr == nil && s.takeAbandonedLocked(msg.RequestID) {
		b.mu.Unlock()
		b.logger.Info("丢弃浏览器插件晚到的结果（平台已放弃该请求）", "kind", kind)
		return true
	}
	if sr == nil || sr.kind != want {
		b.mu.Unlock()
		return b.protocolViolation(c, kind+" 对应的 requestId 不存在")
	}
	delete(s.simple, msg.RequestID)
	b.mu.Unlock()
	if msg.OK == nil || !*msg.OK {
		sr.reply <- simpleReply{err: &Error{Code: CodeInvalidMessage, Message: kind + ".ok 必须为 true"}}
		return true
	}
	sr.reply <- simpleReply{raw: append(json.RawMessage(nil), raw...)}
	return true
}

// takeSimpleErrorLocked 若 error 帧属于简单请求则取出等待者。调用方须持有 b.mu。
// 晚到结果的记录上限与保留时间（ADR-499）。
const (
	abandonedMax = 256
	abandonedTTL = 10 * time.Minute
)

// abandonLocked 记录平台已放弃的请求；超过上限时先清理过期的，仍满则丢掉最早的一条。调用方须持有 b.mu。
func (s *session) abandonLocked(requestID string, now time.Time) {
	if s.abandoned == nil {
		s.abandoned = make(map[string]time.Time)
	}
	if len(s.abandoned) >= abandonedMax {
		oldestID, oldest := "", now
		for id, at := range s.abandoned {
			if now.Sub(at) > abandonedTTL {
				delete(s.abandoned, id)
				continue
			}
			if at.Before(oldest) {
				oldestID, oldest = id, at
			}
		}
		if len(s.abandoned) >= abandonedMax && oldestID != "" {
			delete(s.abandoned, oldestID)
		}
	}
	s.abandoned[requestID] = now
}

// takeAbandonedLocked 报告 requestId 是否为平台已放弃的请求（并移除记录）。调用方须持有 b.mu。
func (s *session) takeAbandonedLocked(requestID string) bool {
	at, ok := s.abandoned[requestID]
	if !ok {
		return false
	}
	delete(s.abandoned, requestID)
	return time.Since(at) <= abandonedTTL
}

func (s *session) takeSimpleLocked(requestID string) *simpleRequest {
	sr := s.simple[requestID]
	if sr != nil {
		delete(s.simple, requestID)
	}
	return sr
}

// failSimpleLocked 让全部在途简单请求失败（断线/停止）。调用方须持有 b.mu。
func (s *session) failSimpleLocked(code, msg string) {
	for id, sr := range s.simple {
		select {
		case sr.reply <- simpleReply{err: &Error{Code: code, Message: msg}}:
		default:
		}
		delete(s.simple, id)
	}
}
