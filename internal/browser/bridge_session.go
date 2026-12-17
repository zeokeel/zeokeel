package browser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// sessionCount 返回当前会话数（测试与指标用）。
func (b *Bridge) sessionCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

// sessionProbe 在锁内读取会话状态快照（测试用，避免直接访问受 Bridge.mu 保护的字段）。
func (b *Bridge) sessionProbe(id string) (exists, connected bool, grants int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[id]
	if s == nil {
		return false, false, 0
	}
	return true, s.conn != nil, len(s.grants)
}

// StartSession 创建一次浏览器桥会话并返回连接信息。
// BlockedHosts 是平台设置快照（nil 时使用 Options.BlockedHosts；两者都没有则拒绝创建，fail-closed）。
// 原始 token 只返回一次，Bridge 内存只保存其 SHA-256；connectUrl 只含公开 sessionId。
func (b *Bridge) StartSession(_ context.Context, req StartSessionRequest) (SessionInfo, error) {
	if req.UserID == uuid.Nil {
		return SessionInfo{}, errors.New("browser: 缺少会话用户")
	}
	if err := validateTaskID(req.TaskID); err != nil {
		return SessionInfo{}, err
	}
	blocked := req.BlockedHosts
	if blocked == nil {
		// 读取最近一次 ApplyPolicy 的默认策略快照（未显式给出时）；无默认策略则拒绝（fail-closed）。
		b.mu.Lock()
		blocked = b.opts.BlockedHosts
		b.mu.Unlock()
	}
	if blocked == nil {
		return SessionInfo{}, errors.New("browser: 缺少站点策略（blockedHosts），拒绝创建会话")
	}
	norm, err := NormalizeBlockedHosts(blocked)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("browser: 站点策略非法: %w", err)
	}
	ttl := req.TTL
	if ttl == 0 {
		ttl = b.opts.SessionTTL
	}
	if ttl < 0 {
		return SessionInfo{}, errors.New("browser: 会话有效期不能为负")
	}
	id, err := newSessionID()
	if err != nil {
		return SessionInfo{}, fmt.Errorf("browser: 生成会话 ID 失败: %w", err)
	}
	token, err := newToken()
	if err != nil {
		return SessionInfo{}, fmt.Errorf("browser: 生成接入令牌失败: %w", err)
	}
	now := time.Now()
	s := &session{
		id:           id,
		tokenHash:    sha256.Sum256([]byte(token)),
		userID:       req.UserID,
		taskID:       req.TaskID,
		expiresAt:    now.Add(ttl),
		createdAt:    now,
		blockedHosts: b.withPlatformHost(norm),
		grants:       make(map[string]time.Time),
		tabBusy:      make(map[int]string),
		requests:     make(map[string]*requestState),
		seenRequests: make(map[string]struct{}),
		approvals:    make(map[string]struct{}),
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return SessionInfo{}, errors.New("browser: 浏览器桥已关闭")
	}
	if b.disabled {
		b.mu.Unlock()
		return SessionInfo{}, ErrDisabled
	}
	b.sessions[id] = s
	b.mu.Unlock()
	return SessionInfo{
		SessionID:  id,
		Token:      token,
		ConnectURL: b.connectBase + "?session=" + url.QueryEscape(id),
		ExpiresAt:  s.expiresAt,
	}, nil
}

// StopSession 停止指定会话：仅会话所有者或平台管理员（actorIsPlatformAdmin）可以停止；
// 不存在、已停止或非本人（非管理员）时返回 (false, nil)（不泄露会话是否存在）。
func (b *Bridge) StopSession(_ context.Context, sessionID string, actor uuid.UUID, actorIsPlatformAdmin bool) (bool, error) {
	b.mu.Lock()
	s := b.sessions[sessionID]
	if s == nil || s.closed {
		b.mu.Unlock()
		return false, nil
	}
	if !actorIsPlatformAdmin && s.userID != actor {
		b.mu.Unlock()
		return false, nil
	}
	c := b.removeSessionLocked(s, CodeSessionClosed, "浏览器会话已被停止")
	b.mu.Unlock()
	if c != nil {
		c.shutdown(true)
	}
	return true, nil
}

// StopUserSessions 停止某用户的全部会话（对应 /me/browser「断开全部连接」），返回停止数量。
func (b *Bridge) StopUserSessions(_ context.Context, userID uuid.UUID) (int, error) {
	b.mu.Lock()
	var conns []*connState
	n := 0
	for id, s := range b.sessions {
		if s.userID != userID || s.closed {
			continue
		}
		if c := b.removeSessionLocked(s, CodeSessionClosed, "浏览器会话已被用户断开"); c != nil {
			conns = append(conns, c)
		}
		delete(b.sessions, id)
		n++
	}
	b.mu.Unlock()
	for _, c := range conns {
		c.shutdown(true)
	}
	return n, nil
}

// ApplyPolicy 校验并推送新的站点黑名单快照到全部会话；推送失败的连接会被关闭（fail-closed，不能继续使用旧策略）。
// 非法策略返回错误且不修改任何会话。
func (b *Bridge) ApplyPolicy(_ context.Context, blockedHosts []string) error {
	norm, err := NormalizeBlockedHosts(blockedHosts)
	if err != nil {
		return err
	}
	type target struct {
		c     *connState
		hosts []string
	}
	var targets []target
	b.mu.Lock()
	// 同步更新默认策略快照：之后 StartSession 未显式给出策略时使用最新值。
	b.opts.BlockedHosts = append([]string{}, norm...)
	for _, s := range b.sessions {
		s.blockedHosts = b.withPlatformHost(norm)
		if s.conn != nil {
			targets = append(targets, target{c: s.conn, hosts: append([]string{}, s.blockedHosts...)})
		}
	}
	b.mu.Unlock()
	failed := 0
	var firstErr error
	for _, t := range targets {
		if err := t.c.sendJSON(policyMessage{Type: "policy", BlockedHosts: t.hosts}); err != nil {
			// 无法把新策略推送给扩展：关闭连接，扩展侧不能再按旧策略执行（fail-closed）。
			b.logger.Warn("推送浏览器站点策略失败，关闭连接", "error", err)
			t.c.shutdown(false)
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if failed > 0 {
		// 策略已写入内存/DB，但并非所有已连接会话都收到：必须把失败返回给调用方（平台返回 unavailable + saved=true）。
		return fmt.Errorf("向 %d/%d 个浏览器连接推送站点策略失败: %w", failed, len(targets), firstErr)
	}
	return nil
}

// Activity 返回活动时间线（按完成/写入顺序倒序，最新在前）。
func (b *Bridge) Activity(_ context.Context, filter ActivityFilter) (ActivityPage, error) {
	return b.activity.query(filter), nil
}

// addActivity 写入一条活动记录（At 为零时取当前时间）。
func (b *Bridge) addActivity(e ActivityEntry) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	b.activity.add(e)
}

func (b *Bridge) cleanupExpired() {
	now := time.Now()
	var conns []*connState
	b.mu.Lock()
	for id, s := range b.sessions {
		if s.closed || now.Before(s.expiresAt) {
			continue
		}
		if c := b.removeSessionLocked(s, CodeSessionExpired, "浏览器会话已过期"); c != nil {
			conns = append(conns, c)
		}
		delete(b.sessions, id)
	}
	b.mu.Unlock()
	for _, c := range conns {
		c.shutdown(true)
	}
}

// removeSessionLocked 标记关闭、从会话表移除，并清理连接/在途请求/授权；返回原连接（调用方解锁后关闭）。
func (b *Bridge) removeSessionLocked(s *session, code, msg string) *connState {
	if s.closed {
		return nil
	}
	s.closed = true
	delete(b.sessions, s.id)
	c := s.conn
	if c != nil {
		b.detachLocked(s, c, code, msg)
	}
	return c
}

// detachLocked 解绑连接、清空域级授权、让在途请求失败（同一 tab 锁一并释放）。
func (b *Bridge) detachLocked(s *session, c *connState, code, msg string) {
	if s.conn != c {
		return
	}
	s.conn = nil
	s.connGen++
	if code != CodeSessionClosed || msg != "浏览器连接已断开" {
		c.notifyClose.Store(true)
	}
	s.grants = make(map[string]time.Time)
	err := &Error{Code: code, Message: msg}
	for _, req := range s.requests {
		b.completeRequestLocked(s, req, reqOutcome{err: err})
	}
	s.requests = make(map[string]*requestState)
	s.tabBusy = make(map[int]string)
	// 保护记录只对本连接有效：重连后扩展对旧连接留下的保护期请求一律本地拒绝（ADR-192）。
	s.guards = nil
	s.failSimpleLocked(code, msg)
}

// completeRequestLocked 以首个结果结束请求（后续结果忽略）；调用方须持有 Bridge.mu。
func (b *Bridge) completeRequestLocked(_ *session, req *requestState, out reqOutcome) bool {
	if req.finished {
		return false
	}
	req.finished = true
	if req.cancel != nil {
		req.cancel()
	}
	req.done <- out
	return true
}

// completeRequest 是 completeRequestLocked 的加锁版本。
func (b *Bridge) completeRequest(_ *session, req *requestState, out reqOutcome) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.completeRequestLocked(nil, req, out)
}

func (b *Bridge) releaseRequestLocked(s *session, req *requestState) {
	if s.requests[req.requestID] == req {
		delete(s.requests, req.requestID)
	}
	if s.tabBusy[req.tabID] == req.requestID {
		delete(s.tabBusy, req.tabID)
	}
}

func (b *Bridge) releaseAfterAbort(s *session, req *requestState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.releaseRequestLocked(s, req)
}

func (s *session) rememberRequestLocked(requestID string) {
	s.seenRequests[requestID] = struct{}{}
	s.seenOrder = append(s.seenOrder, requestID)
	for len(s.seenOrder) > maxSeenRequestIDs {
		oldest := s.seenOrder[0]
		s.seenOrder = s.seenOrder[1:]
		delete(s.seenRequests, oldest)
	}
}

func (s *session) rememberApprovalLocked(approvalID string) {
	s.approvals[approvalID] = struct{}{}
	s.approvalOrder = append(s.approvalOrder, approvalID)
	for len(s.approvalOrder) > maxSeenApprovals {
		oldest := s.approvalOrder[0]
		s.approvalOrder = s.approvalOrder[1:]
		delete(s.approvals, oldest)
	}
}

func (s *session) hasApprovalLocked(approvalID string) bool {
	_, ok := s.approvals[approvalID]
	return ok
}

func newSessionID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "zbt_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

func newRequestID() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "ev-" + hex.EncodeToString(buf), nil
}

func validateTaskID(taskID string) error {
	if taskID == "" {
		return nil
	}
	if utf8.RuneCountInString(taskID) > maxTaskIDLength {
		return fmt.Errorf("taskId 超过 %d 字符", maxTaskIDLength)
	}
	for _, r := range taskID {
		if unicode.IsControl(r) {
			return errors.New("taskId 不能包含控制字符")
		}
	}
	return nil
}
