package browser

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// 多实例共享（ADR-294，第 20.6.5 节）：连接码与在线状态可交给平台库，任一实例生成连接码、任一实例兑换；
// 设备列表、管理员概况与助理工具集读共享在线状态。动作中继与确认在平台侧（cmd/zeokeel）实现。

// ErrPairingNotFound 表示连接码不存在或已被使用。
var ErrPairingNotFound = errors.New("browser: 连接码不存在或已被使用")

// PairingStore 是连接码共享存储：只存码的 SHA-256。
type PairingStore interface {
	// SavePairing 保存连接码（同一用户只保留最新一个）。
	SavePairing(ctx context.Context, codeHash [32]byte, userID uuid.UUID, expiresAt time.Time) error
	// TakePairing 取出并删除连接码；不存在时返回 ErrPairingNotFound（过期由调用方判断）。
	TakePairing(ctx context.Context, codeHash [32]byte) (userID uuid.UUID, expiresAt time.Time, err error)
	// ClearPairings 删除全部连接码（关闭浏览器连接时）。
	ClearPairings(ctx context.Context) error
}

// PresenceStore 是在线连接共享存储。
type PresenceStore interface {
	// SyncPresence 用本实例当前的在线连接整体替换该实例的记录并刷新心跳。
	SyncPresence(ctx context.Context, instanceID string, conns []Connection, at time.Time) error
}

// HasSession 报告会话是否由本实例承接且仍有连接（动作路由用）。
func (b *Bridge) HasSession(sessionID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[sessionID]
	return s != nil && !s.closed && s.conn != nil
}

// kickPresence 请求尽快同步一次在线状态（不阻塞）。
func (b *Bridge) kickPresence() {
	if b.opts.Presence == nil || b.presenceKick == nil {
		return
	}
	select {
	case b.presenceKick <- struct{}{}:
	default:
	}
}

// syncPresence 把本实例的在线连接写入共享存储（禁用时写空集）。
func (b *Bridge) syncPresence(ctx context.Context) {
	if b.opts.Presence == nil {
		return
	}
	conns := []Connection{}
	if b.Enabled() {
		conns = b.Connections(uuid.Nil)
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := b.opts.Presence.SyncPresence(c, b.opts.InstanceID, conns, time.Now()); err != nil {
		b.logger.Warn("同步浏览器在线状态失败", "error", err)
	}
}

// grantResult 是域级授权审计 / 活动的结果；任务授权注明来源（ADR-293）。
func grantResult(origin string, at time.Time, taskGrant bool) map[string]any {
	m := map[string]any{"granted": true, "origin": origin, "grantedAt": at}
	if taskGrant {
		m["reason"] = "task_grant"
	}
	return m
}
