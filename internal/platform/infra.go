package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- CallLogSink（第 10.8 节 call_log）----

// CallLogEntry 是 platform.call_log 的一行，字段与 registry.CallLogEntry 一一对应。
type CallLogEntry struct {
	ID           uuid.UUID
	At           time.Time
	UserID       uuid.UUID // uuid.Nil 写为 NULL（未认证）
	ClientID     string
	Channel      contract.Channel
	AppKey       string
	Env          contract.Env // v2：调用所在环境（第 6.20.4 节）
	CapabilityID string
	Outcome      string // ok | error
	ErrorCode    string
	ErrorMessage string // ADR-467：错误消息（registry 已脱敏并截断到 2000 字符）
	ErrorReason  string // ADR-467：错误 details.reason
	DurationMs   int
	IP           string
	TraceID      string
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// WriteCallLogs 以一条 INSERT … SELECT unnest(...) 批量写入调用日志；空字符串与非法 IP 写为 NULL。
func (s *Service) WriteCallLogs(ctx context.Context, entries []CallLogEntry) error {
	if len(entries) == 0 {
		return nil
	}
	n := len(entries)
	ids, users := make([]uuid.UUID, n), make([]*uuid.UUID, n)
	ats := make([]time.Time, n)
	clients, apps, codes, ips, traces := make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
	msgs, reasons := make([]*string, n), make([]*string, n)
	channels, caps, outcomes, envs := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	durations := make([]int32, n)
	for i, e := range entries {
		ids[i], ats[i], channels[i], caps[i], outcomes[i], durations[i] = e.ID, e.At, string(e.Channel), e.CapabilityID, e.Outcome, int32(e.DurationMs)
		envs[i] = e.Env.String()
		if e.UserID != uuid.Nil {
			u := e.UserID
			users[i] = &u
		}
		clients[i], apps[i], codes[i], traces[i] = nullIfEmpty(e.ClientID), nullIfEmpty(e.AppKey), nullIfEmpty(e.ErrorCode), nullIfEmpty(e.TraceID)
		msgs[i], reasons[i] = nullIfEmpty(e.ErrorMessage), nullIfEmpty(e.ErrorReason)
		if addr, err := netip.ParseAddr(e.IP); err == nil {
			ip := addr.String()
			ips[i] = &ip
		}
	}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.call_log
(id, at, user_id, client_id, channel, app_key, capability_id, outcome, error_code, duration_ms, ip, trace_id, env, error_message, error_reason)
SELECT id, at, user_id, client_id, channel, app_key, capability_id, outcome, error_code, duration_ms, ip::inet, trace_id, env, error_message, error_reason
FROM unnest($1::uuid[], $2::timestamptz[], $3::uuid[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::int[], $11::text[], $12::text[], $13::text[], $14::text[], $15::text[])
  AS x(id, at, user_id, client_id, channel, app_key, capability_id, outcome, error_code, duration_ms, ip, trace_id, env, error_message, error_reason)`,
			ids, ats, users, clients, channels, apps, caps, outcomes, codes, durations, ips, traces, envs, msgs, reasons)
		return err
	})
	if err != nil {
		return fmt.Errorf("写入调用日志（%d 条）: %w", n, err)
	}
	return nil
}

// ---- ServiceAccounts ----

// IsServiceAccount 报告用户是否为服务账号（users.is_service）；用户不存在时为 false。
func (s *Service) IsServiceAccount(ctx context.Context, userID uuid.UUID) (bool, error) {
	var svc bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT is_service FROM platform.users WHERE id = $1`, userID).Scan(&svc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return false, fmt.Errorf("读取用户 %s: %w", userID, err)
	}
	return svc, nil
}

// ---- AppStates ----

// AppStateInfo 与 registry.AppState 同构；MCPStage 为字符串（off/readonly/write_confirm/write），由适配器用 registry.ParseMCPStage 转换。
type AppStateInfo struct {
	Status                string
	MCPStage              string
	ApprovalDecideConfirm contract.ConfirmPolicy
	// TestEnvStatus 是 platform.app.test_env_status（v2，第 6.20.1 节）。
	TestEnvStatus string
}

// AppStates 缓存应用状态与客户端策略，收到 NOTIFY 时失效（第 4.3 节）。
// 应用的 MCP stage 与 approval_decide_confirm 来自当前快照（Deps.Apps），默认 readonly / human（第 10.9.3 节）。
type AppStates struct {
	s        *Service
	mu       sync.Mutex
	apps     map[string]AppStateInfo
	policies map[string]ClientPolicy
	policyOK bool
}

// NewAppStates 创建缓存；调用方把 store.Listener 收到的事件交给 HandleEvent，重连后调用 InvalidateAll。
func NewAppStates(s *Service) *AppStates {
	return &AppStates{s: s, apps: map[string]AppStateInfo{}}
}

// AppState 返回应用状态；应用不存在（或已删除）时返回 not_found。
func (a *AppStates) AppState(ctx context.Context, app string) (AppStateInfo, error) {
	a.mu.Lock()
	st, ok := a.apps[app]
	a.mu.Unlock()
	if ok {
		return st, nil
	}
	var status, testStatus string
	err := a.s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, test_env_status FROM platform.app WHERE key = $1 AND status <> 'deleted'`, app).Scan(&status, &testStatus)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AppStateInfo{}, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", app)
	}
	if err != nil {
		return AppStateInfo{}, fmt.Errorf("读取应用 %s 状态: %w", app, err)
	}
	st = AppStateInfo{Status: status, MCPStage: StageReadonly, ApprovalDecideConfirm: contract.ConfirmHuman, TestEnvStatus: testStatus}
	if a.s.d.Apps != nil {
		if stage, decide, ok := a.s.d.Apps.MCPSettings(app); ok {
			if _, valid := stageRank[stage]; valid {
				st.MCPStage = stage
			}
			if decide != "" {
				st.ApprovalDecideConfirm = decide
			}
		}
	}
	a.mu.Lock()
	a.apps[app] = st
	a.mu.Unlock()
	return st, nil
}

// ClientStageLimit 返回客户端策略对该客户端访问该应用的上限：没有策略为 write，应用不在允许列表中为 off。
func (a *AppStates) ClientStageLimit(ctx context.Context, clientID, app string) (string, error) {
	a.mu.Lock()
	pol, ok := a.policies, a.policyOK
	a.mu.Unlock()
	if !ok {
		var raw json.RawMessage
		err := a.s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			raw, err = store.GetSetting(ctx, tx, SettingClientPolicy)
			if errors.Is(err, store.ErrNotFound) {
				raw, err = nil, nil
			}
			return err
		})
		if err != nil {
			return "", fmt.Errorf("读取客户端策略: %w", err)
		}
		pol = map[string]ClientPolicy{}
		if len(raw) > 0 && string(raw) != "null" {
			if pol, err = ParseClientPolicy(raw); err != nil {
				// 损坏的策略按全部关闭处理（安全默认），并记录日志
				a.s.d.Logger.Error("mcp.client_policy 无效", "error", err)
				return StageOff, nil
			}
		}
		a.mu.Lock()
		a.policies, a.policyOK = pol, true
		a.mu.Unlock()
	}
	return clientStage(pol, clientID, app), nil
}

// HandleEvent 按 NOTIFY 事件失效缓存。
func (a *AppStates) HandleEvent(ev store.Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch ev.Type {
	case store.EventAppStatus, store.EventSnapshotChanged, store.EventDSLPublished:
		if ev.App == "" {
			a.apps = map[string]AppStateInfo{}
		} else {
			delete(a.apps, ev.App)
		}
	case store.EventSettingsChanged:
		if ev.Key == "" || ev.Key == SettingClientPolicy {
			a.policies, a.policyOK = nil, false
		}
	}
}

// InvalidateAll 清空全部缓存（LISTEN 连接重连后调用，可能错过了事件）。
func (a *AppStates) InvalidateAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apps = map[string]AppStateInfo{}
	a.policies, a.policyOK = nil, false
}

// ---- 实例登记（第 5 章启动第 5 步、第 4.5.1 节）----

// RunInstance 登记实例，每 interval（规格为 10 秒）更新心跳，ctx 取消时删除实例行。
// 阻塞直到 ctx 取消；由调用方用 run.Go 启动（platform 位于第 3 层，不能使用 run）。
func (s *Service) RunInstance(ctx context.Context, in store.Instance, interval time.Duration) error {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if in.LastSeen.IsZero() {
		in.LastSeen = s.d.Now()
	}
	register := func(ctx context.Context) error {
		return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error { return store.RegisterInstance(ctx, tx, in) })
	}
	if err := register(ctx); err != nil {
		return fmt.Errorf("登记实例: %w", err)
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// 退出时用独立的短超时 context 删除实例行
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := s.platformWrite(dctx, func(ctx context.Context, tx pgx.Tx) error { return store.DeleteInstance(ctx, tx, in.ID) }); err != nil {
				return fmt.Errorf("删除实例行: %w", err)
			}
			return nil
		case <-t.C:
			err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error { return store.HeartbeatInstance(ctx, tx, in.ID, s.d.Now()) })
			if errors.Is(err, store.ErrNotFound) { // 被清理后重新登记
				in.LastSeen = s.d.Now()
				err = register(ctx)
			}
			if err != nil && ctx.Err() == nil {
				s.d.Logger.Warn("实例心跳失败", "instance", in.ID, "error", err)
			}
		}
	}
}
