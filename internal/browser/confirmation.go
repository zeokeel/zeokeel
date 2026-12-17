package browser

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// 浏览器确认中心（生产确认队列，第 20.6.5、16.8 节）。
//
// 该文件实现内存态的待确认队列：ConfirmationQueue 实现 Confirmer（Confirm 阻塞等待用户决定、到期或取消），
// 并提供 List / Decide 供平台能力 platform.browser.confirmation.list / decide 读取与决定。
// 队列由 cmd/zeokeel 的 browserRuntime 持有并委托（Confirmer: rt 注入 Bridge）。
//
// 安全约束（fail-closed）：
//   - 只有用户明确允许（Decide(..., true)）时 Confirm 才返回 true；到期、取消、错误、未知状态一律 false；
//   - 仅确认所有者可决定（非本人按不存在处理）；
//   - 已决定重复调用幂等返回当前终态，不会二次唤醒/二次放行；
//   - 同一 pending id 不允许并发登记两个等待者（重复进入 fail-closed）；
//   - 到期/取消后 pending 被清理；已决定/已过期条目作为 tombstone 短暂保留以支持幂等重试，之后清理。

// 确认终态（与 platform.BrowserConfirmationStatus 的取值一致）。
const (
	ConfirmationAllowed = "allowed"
	ConfirmationDenied  = "denied"
	ConfirmationExpired = "expired"
)

// 确认中心默认参数。
const (
	defaultConfirmationTimeout    = 20 * time.Second
	defaultConfirmationTombstone  = 2 * time.Minute
	defaultConfirmationMaxEntries = 4096
	maxConfirmationIDLength       = 300
)

// ErrConfirmationExpired 表示用户在确认截止时间前未做决定。
// Confirm 返回 (false, ErrConfirmationExpired)；Bridge 的 askConfirmer 将其记为确认超时（timeout）。
var ErrConfirmationExpired = errors.New("browser: 确认已过期")

// PendingConfirmation 是等待用户确认的浏览器动作（域级授权或逐次网络请求）。
// 仅含展示与决定所需信息，不含接入令牌、连接 URL 或内部等待通道。
type PendingConfirmation struct {
	// ID 是待确认动作的不透明标识：domain_grant 为 bconf_<uuid>；network_request 为 <sessionId>:<approvalId>。
	ID string
	// Kind 为 ConfirmDomainGrant（domain_grant）或 ConfirmNetworkRequest（network_request）。
	Kind string
	// UserID 是必须由本人决定的用户（不进入对外输出）。
	UserID uuid.UUID
	// TaskID 是触发动作的 Agent 任务（可空）。
	TaskID string
	// SessionID 是公开会话句柄（非接入令牌）。
	SessionID string
	// Origin：domain_grant 为待授权的 origin；network_request 为页面 origin（expectedOrigin）。
	Origin string
	// URL：domain_grant 同 Origin；network_request 为被拦截请求的 URL（可能跨源）。
	URL string
	// Method / ResourceType 仅 network_request 使用（如 POST / XHR）。
	Method       string
	ResourceType string
	// TabID 是动作所在标签页（有则给出）。
	TabID int
	// Script 是触发本次确认的完整脚本（不截断）；ScriptSHA256 为平台独立计算的 SHA-256。
	Script       string
	ScriptSHA256 string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	// Purpose 是助理给员工看的业务说明（如"读取客户列表"，可空）。
	Purpose string
	// AfterScript 为 true 表示请求发生在脚本已结束后的标签页保护期内（ADR-192）。
	AfterScript bool
}

// ConfirmationQueueOptions 是 ConfirmationQueue 的可选参数。
type ConfirmationQueueOptions struct {
	// DefaultTimeout 是请求未给出 Deadline 时的默认等待时间，默认 20 秒。
	DefaultTimeout time.Duration
	// TombstoneTTL 是已决定/已过期条目保留（支持幂等重试）的时长，默认 2 分钟。
	TombstoneTTL time.Duration
	// MaxEntries 是队列条目上限的目标值（超出时只淘汰终态 tombstone，pending 不淘汰），默认 4096。
	MaxEntries int
	// Now 供测试注入时钟；默认 time.Now。
	Now func() time.Time
}

type confirmationState int

const (
	confirmationPending confirmationState = iota
	confirmationAllowed
	confirmationDenied
	confirmationExpired
)

type pendingConfirmationEntry struct {
	rec         PendingConfirmation
	state       confirmationState
	wake        chan struct{} // 容量 1：终态变更时唤醒等待者（只发一次有效信号）
	retainUntil time.Time     // 终态 tombstone 清理时间
}

// signal 非阻塞唤醒等待者（仅首个终态转换调用）。
func (e *pendingConfirmationEntry) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// ConfirmationQueue 是内存态的浏览器确认队列，实现 Confirmer。并发安全。
type ConfirmationQueue struct {
	opts ConfirmationQueueOptions

	mu    sync.Mutex
	items map[string]*pendingConfirmationEntry
}

// NewConfirmationQueue 创建确认队列（参数零值取默认值）。
func NewConfirmationQueue(opts ConfirmationQueueOptions) *ConfirmationQueue {
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = defaultConfirmationTimeout
	}
	if opts.TombstoneTTL <= 0 {
		opts.TombstoneTTL = defaultConfirmationTombstone
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = defaultConfirmationMaxEntries
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &ConfirmationQueue{opts: opts, items: make(map[string]*pendingConfirmationEntry)}
}

func (q *ConfirmationQueue) now() time.Time { return q.opts.Now() }

// confirmationID 计算待确认条目的唯一 id。
//   - domain_grant：bconf_<uuid>（每次生成唯一 id）；
//   - network_request：<sessionId>:<approvalId>（同一会话内 approvalId 由 Bridge 去重保证唯一，跨会话以 sessionId 前缀避免碰撞）。
func confirmationID(req ConfirmationRequest) (string, error) {
	if req.UserID == uuid.Nil {
		return "", errors.New("browser: 确认缺少用户")
	}
	if req.Origin == "" {
		return "", errors.New("browser: 确认缺少 origin")
	}
	switch req.Kind {
	case ConfirmDomainGrant:
		return "bconf_" + uuid.NewString(), nil
	case ConfirmNetworkRequest:
		if req.SessionID == "" || req.ApprovalID == "" {
			return "", errors.New("browser: 逐次确认缺少 sessionId 或 approvalId")
		}
		id := req.SessionID + ":" + req.ApprovalID
		if utf8.RuneCountInString(id) > maxConfirmationIDLength {
			return "", fmt.Errorf("browser: 确认 ID 过长（上限 %d 字符）", maxConfirmationIDLength)
		}
		return id, nil
	default:
		return "", fmt.Errorf("browser: 未知的确认类型 %q", req.Kind)
	}
}

// Confirm 实现 Confirmer：登记待确认条目并阻塞等待用户 Decide、ctx 取消或到期。
//
// 返回：
//   - 用户允许： (true, nil)；
//   - 用户拒绝： (false, nil)；
//   - 到期未决定： (false, ErrConfirmationExpired)（绝不自动放行）；
//   - ctx 取消： (false, ctx.Err())（若取消时已作出终态决定，则按该终态返回）；
//   - 输入非法或同 id 已存在 pending/已决条目： (false, error)（fail-closed）。
func (q *ConfirmationQueue) Confirm(ctx context.Context, req ConfirmationRequest) (bool, error) {
	now := q.now()
	id, err := confirmationID(req)
	if err != nil {
		return false, err
	}
	expiresAt := req.Deadline
	if expiresAt.IsZero() {
		expiresAt = now.Add(q.opts.DefaultTimeout)
	}
	if !expiresAt.After(now) {
		// 截止时间已过：直接拒绝，不登记 pending。
		return false, ErrConfirmationExpired
	}
	pageURL := req.URL
	if pageURL == "" {
		pageURL = req.Origin
	}
	rec := PendingConfirmation{
		ID: id, Kind: req.Kind, UserID: req.UserID, TaskID: req.TaskID, SessionID: req.SessionID,
		Origin: req.Origin, URL: pageURL, Method: req.Method, ResourceType: req.ResourceType, TabID: req.TabID,
		Script: req.Script, ScriptSHA256: req.ScriptSHA256, CreatedAt: now, ExpiresAt: expiresAt,
		Purpose: req.Purpose, AfterScript: req.AfterScript,
	}
	e := &pendingConfirmationEntry{rec: rec, state: confirmationPending, wake: make(chan struct{}, 1)}

	q.mu.Lock()
	q.sweepLocked(now)
	if _, exists := q.items[id]; exists {
		q.mu.Unlock()
		return false, fmt.Errorf("browser: 确认 ID %q 已存在", id)
	}
	q.items[id] = e
	q.mu.Unlock()

	timer := time.NewTimer(time.Until(expiresAt))
	defer timer.Stop()
	for {
		select {
		case <-e.wake:
			q.mu.Lock()
			st := e.state
			q.mu.Unlock()
			switch st {
			case confirmationAllowed:
				return true, nil
			case confirmationDenied:
				return false, nil
			case confirmationExpired:
				return false, ErrConfirmationExpired
			}
			// pending：伪唤醒，继续等待。
		case <-ctx.Done():
			q.mu.Lock()
			st := e.state
			if st == confirmationPending {
				// 取消：移除 pending（不保留 tombstone，之后 Decide 按不存在处理）。
				delete(q.items, id)
				q.mu.Unlock()
				return false, ctx.Err()
			}
			q.mu.Unlock()
			switch st {
			case confirmationAllowed:
				return true, nil
			case confirmationDenied:
				return false, nil
			default:
				return false, ErrConfirmationExpired
			}
		case <-timer.C:
			q.mu.Lock()
			st := e.state
			if st == confirmationPending {
				e.state = confirmationExpired
				e.retainUntil = q.now().Add(q.opts.TombstoneTTL)
				q.trimLocked()
				q.mu.Unlock()
				return false, ErrConfirmationExpired
			}
			q.mu.Unlock()
			switch st {
			case confirmationAllowed:
				return true, nil
			case confirmationDenied:
				return false, nil
			default:
				return false, ErrConfirmationExpired
			}
		}
	}
}

// List 返回该用户未决且未过期的确认（按 createdAt 升序，同刻按 id 升序）。不返回其他用户的条目。
func (q *ConfirmationQueue) List(userID uuid.UUID) []PendingConfirmation {
	now := q.now()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked(now)
	out := make([]PendingConfirmation, 0)
	for _, e := range q.items {
		if e.state != confirmationPending || e.rec.UserID != userID {
			continue
		}
		if !now.Before(e.rec.ExpiresAt) {
			continue
		}
		out = append(out, e.rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// Decide 记录用户决定（allow=true 允许 / false 拒绝）。
//
// 返回 (status, found)：
//   - found=false：id 不存在、非本人或已超过 tombstone 保留期（调用方按 not_found 处理，不泄露存在性）；
//   - pending：首个决定生效并唤醒等待者（只唤醒一次）；返回 allowed/denied；
//   - 已决定：幂等返回当前终态（allowed/denied），不会翻转或二次唤醒；
//   - 已过期：返回 expired（tombstone 保留至到期后 TombstoneTTL；之后 found=false）。
func (q *ConfirmationQueue) Decide(userID uuid.UUID, id string, allow bool) (string, bool) {
	now := q.now()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked(now)
	e := q.items[id]
	if e == nil || e.rec.UserID != userID {
		return "", false
	}
	switch e.state {
	case confirmationPending:
		if !now.Before(e.rec.ExpiresAt) {
			// 防御：sweep 已处理到期条目；这里兜底为 expired。
			e.state = confirmationExpired
			e.retainUntil = now.Add(q.opts.TombstoneTTL)
			e.signal()
			q.trimLocked()
			return ConfirmationExpired, true
		}
		if allow {
			e.state = confirmationAllowed
		} else {
			e.state = confirmationDenied
		}
		e.retainUntil = now.Add(q.opts.TombstoneTTL)
		e.signal()
		q.trimLocked()
		if allow {
			return ConfirmationAllowed, true
		}
		return ConfirmationDenied, true
	case confirmationAllowed:
		return ConfirmationAllowed, true
	case confirmationDenied:
		return ConfirmationDenied, true
	default:
		return ConfirmationExpired, true
	}
}

// sweepLocked 把已过期的 pending 转为 expired（并唤醒等待者），并清理超过保留期的 tombstone。调用方须持有 q.mu。
func (q *ConfirmationQueue) sweepLocked(now time.Time) {
	for id, e := range q.items {
		if e.state == confirmationPending {
			if !now.Before(e.rec.ExpiresAt) {
				e.state = confirmationExpired
				e.retainUntil = now.Add(q.opts.TombstoneTTL)
				e.signal()
			}
			continue
		}
		if !now.Before(e.retainUntil) {
			delete(q.items, id)
		}
	}
	q.trimLocked()
}

// trimLocked 限制队列规模：只淘汰终态 tombstone（最早到期的先淘汰），pending 永不淘汰。调用方须持有 q.mu。
func (q *ConfirmationQueue) trimLocked() {
	if len(q.items) <= q.opts.MaxEntries {
		return
	}
	type cand struct {
		id    string
		until time.Time
	}
	cands := make([]cand, 0, len(q.items))
	for id, e := range q.items {
		if e.state != confirmationPending {
			cands = append(cands, cand{id: id, until: e.retainUntil})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].until.Equal(cands[j].until) {
			return cands[i].id < cands[j].id
		}
		return cands[i].until.Before(cands[j].until)
	})
	for _, c := range cands {
		if len(q.items) <= q.opts.MaxEntries {
			break
		}
		delete(q.items, c.id)
	}
}
