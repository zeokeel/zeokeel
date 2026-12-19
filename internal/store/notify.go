package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// LISTEN 通道（第 4.3 节）。
var (
	ChannelEvents = brand.Channel("events") // JSON 事件
	ChannelJobs   = brand.Channel("jobs")   // 队列名
	ChannelOutbox = brand.Channel("outbox") // 应用 key
)

// MaxNotifyPayload 是 NOTIFY payload 的上限（字节）。
const MaxNotifyPayload = 1000

// EventType 是 zeokeel_events 的消息类型；完整清单见第 4.3 节。
type EventType string

// 第 4.3 节的消息类型（新增类型必须先修改规格）。
const (
	EventDSLPublished    EventType = "dsl_published"
	EventSnapshotChanged EventType = "snapshot_changed"
	EventAppStatus       EventType = "app_status"
	EventRolesChanged    EventType = "roles_changed"
	EventSettingsChanged EventType = "settings_changed"
	EventAuthRevoked     EventType = "auth_revoked"
	EventCacheInvalidate EventType = "cache_invalidate"
	// EventAgentTaskEvent 唤醒 Agent 任务事件流的订阅者（key = 任务 ID，ADR-201）；只是唤醒信号，事件内容按 seq 读库。
	EventAgentTaskEvent EventType = "agent_task_event"
)

// bounded: 只读常量表，初始化后不再写入。
var knownEvents = map[EventType]bool{
	EventDSLPublished: true, EventSnapshotChanged: true, EventAppStatus: true, EventRolesChanged: true,
	EventSettingsChanged: true, EventAuthRevoked: true, EventCacheInvalidate: true, EventAgentTaskEvent: true,
}

// Event 是 zeokeel_events 的载荷。字段按类型选用（见第 4.3 节示例）。
type Event struct {
	Type     EventType `json:"type"`
	App      string    `json:"app,omitempty"`
	Env      string    `json:"env,omitempty"` // v2：测试环境为 "test"，缺省为正式版（第 3.9 节）
	Snapshot int64     `json:"snapshot,omitempty"`
	Status   string    `json:"status,omitempty"`
	User     string    `json:"user,omitempty"`
	Client   string    `json:"client,omitempty"`
	Cache    string    `json:"cache,omitempty"`
	Key      string    `json:"key,omitempty"`
}

// Ref 返回事件所指应用的环境限定引用（"<key>" 或 "<key>@test"）；没有 app 时为空。
func (e Event) Ref() string {
	if e.App == "" {
		return ""
	}
	if e.Env == "test" {
		return e.App + TestRefSuffix
	}
	return e.App
}

// EncodeEvent 编码事件；超过 1000 字节时只保留 type、app 与 env（或 user），接收方重新读取数据库。
// App 可以是应用引用 "<key>@test"：编码为 app = <key>、env = "test"。
func EncodeEvent(e Event) (string, error) {
	if !knownEvents[e.Type] {
		return "", fmt.Errorf("未登记的事件类型 %q（第 4.3 节）", e.Type)
	}
	if k, env := SplitAppRef(e.App); env.IsTest() {
		e.App, e.Env = k, "test"
	}
	b, err := json.Marshal(e)
	if err != nil {
		return "", fmt.Errorf("编码事件: %w", err)
	}
	if len(b) <= MaxNotifyPayload {
		return string(b), nil
	}
	short := Event{Type: e.Type, App: e.App, Env: e.Env}
	if short.App == "" {
		short.User = e.User
	}
	b, err = json.Marshal(short)
	if err != nil {
		return "", fmt.Errorf("编码事件: %w", err)
	}
	if len(b) > MaxNotifyPayload {
		b, _ = json.Marshal(Event{Type: e.Type})
	}
	return string(b), nil
}

// DecodeEvent 解码 zeokeel_events 的载荷。
func DecodeEvent(payload string) (Event, error) {
	var e Event
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		return e, fmt.Errorf("解码事件: %w", err)
	}
	return e, nil
}

func checkPayload(channel, payload string) error {
	switch channel {
	case ChannelEvents, ChannelJobs, ChannelOutbox:
	default:
		return fmt.Errorf("未登记的通道 %q", channel)
	}
	if len(payload) > MaxNotifyPayload {
		return fmt.Errorf("NOTIFY payload 为 %d 字节，超过 %d", len(payload), MaxNotifyPayload)
	}
	return nil
}

// Notify 发送通知（在事务中调用时随提交送达）。
func Notify(ctx context.Context, q DBTX, channel, payload string) error {
	if err := checkPayload(channel, payload); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, payload); err != nil {
		return fmt.Errorf("NOTIFY %s: %w", channel, err)
	}
	return nil
}

// NotifyEvent 编码并发送 zeokeel_events 事件。
func NotifyEvent(ctx context.Context, q DBTX, e Event) error {
	p, err := EncodeEvent(e)
	if err != nil {
		return err
	}
	return Notify(ctx, q, ChannelEvents, p)
}

// Notification 是收到的一条通知。
type Notification struct {
	Channel string
	Payload string
}

// ListenerHandler 处理通知与重连。
type ListenerHandler struct {
	// OnNotify 处理每条通知；在 listen 连接的循环中同步调用，应尽快返回。
	OnNotify func(ctx context.Context, n Notification)
	// OnReconnect 在断线重连成功后调用（首次连接不调用）：此时视为全部缓存失效（第 4.3 节）。
	OnReconnect func(ctx context.Context)
	// OnError 报告连接错误（可选）。
	OnError func(err error)
}

// Listener 维护一条独立的 listen 连接（非池），LISTEN 三个通道；断开后以 1 秒起、上限 30 秒的指数退避重连（第 15.11 节）。
type Listener struct {
	connect     func(ctx context.Context) (*pgx.Conn, error)
	h           ListenerHandler
	minBackoff  time.Duration
	maxBackoff  time.Duration
	downSince   atomic.Int64 // 断开时刻（UnixNano）；0 表示已连接
	everStarted atomic.Bool
}

// NewListener 用连接配置创建 Listener（使用 zeokeel_runtime，第 4.3 节）。
func NewListener(cfg *pgx.ConnConfig, h ListenerHandler) *Listener {
	c := cfg.Copy()
	return newListener(func(ctx context.Context) (*pgx.Conn, error) { return pgx.ConnectConfig(ctx, c) }, h)
}

func newListener(connect func(ctx context.Context) (*pgx.Conn, error), h ListenerHandler) *Listener {
	l := &Listener{connect: connect, h: h, minBackoff: time.Second, maxBackoff: 30 * time.Second}
	l.downSince.Store(time.Now().UnixNano())
	return l
}

// DisconnectedFor 返回连接已断开的时长；已连接时为 0。/readyz 在超过 30 秒时失败。
func (l *Listener) DisconnectedFor() time.Duration {
	ds := l.downSince.Load()
	if ds == 0 {
		return 0
	}
	return time.Since(time.Unix(0, ds))
}

// Run 阻塞运行直到 ctx 取消（由调用方用 internal/run 启动）。
func (l *Listener) Run(ctx context.Context) error {
	backoff := l.minBackoff
	for {
		err := l.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if l.downSince.Load() == 0 {
			l.downSince.Store(time.Now().UnixNano())
			backoff = l.minBackoff // 曾经连接成功，退避从头开始
		}
		if err != nil && l.h.OnError != nil {
			l.h.OnError(err)
		}
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		backoff = min(backoff*2, l.maxBackoff)
	}
}

func (l *Listener) session(ctx context.Context) error {
	conn, err := l.connect(ctx)
	if err != nil {
		return fmt.Errorf("listen 连接: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+ChannelEvents+"; LISTEN "+ChannelJobs+"; LISTEN "+ChannelOutbox); err != nil {
		return fmt.Errorf("LISTEN: %w", err)
	}
	l.downSince.Store(0)
	if l.everStarted.Swap(true) && l.h.OnReconnect != nil {
		l.h.OnReconnect(ctx)
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			return fmt.Errorf("等待通知: %w", err)
		}
		if l.h.OnNotify != nil {
			l.h.OnNotify(ctx, Notification{Channel: n.Channel, Payload: n.Payload})
		}
	}
}
