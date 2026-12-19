package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func TestWriteCallLogs(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	trace := uniq("tr")
	entries := []CallLogEntry{
		{ID: uuid.Must(uuid.NewV7()), At: now, UserID: e.admin.UserID, ClientID: "web-console", Channel: contract.ChannelUI, AppKey: "crm",
			CapabilityID: "crm.opportunity.list", Outcome: "ok", DurationMs: 12, IP: "10.0.0.8", TraceID: trace},
		{ID: uuid.Must(uuid.NewV7()), At: now, Channel: contract.ChannelMCP, CapabilityID: "platform.user.me", Outcome: "error",
			ErrorCode: "unauthenticated", DurationMs: 1, TraceID: trace},
	}
	if err := e.svc.WriteCallLogs(ctx, entries); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WriteCallLogs(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1`, trace); n != 2 {
		t.Fatalf("行数 = %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND user_id IS NULL AND client_id IS NULL AND app_key IS NULL
AND ip IS NULL AND error_code = 'unauthenticated'`, trace); n != 1 {
		t.Fatal("空值应写为 NULL")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND ip = '10.0.0.8'::inet AND error_code IS NULL`, trace); n != 1 {
		t.Fatal("ip 应写为 inet")
	}
	// v2：call_log.env（第 6.20.4 节）
	te := entries[0]
	te.ID, te.Env, te.TraceID = uuid.Must(uuid.NewV7()), contract.EnvTest, trace+"t"
	if err := e.svc.WriteCallLogs(ctx, []CallLogEntry{te}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND env = 'test'`, trace+"t"); n != 1 {
		t.Fatal("env 应为 test")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND env = 'prod'`, trace); n != 2 {
		t.Fatal("正式版 env = prod")
	}
	// 非法 IP 不应让整批失败
	bad := entries[0]
	bad.ID, bad.IP, bad.TraceID = uuid.Must(uuid.NewV7()), "not-an-ip", trace+"b"
	if err := e.svc.WriteCallLogs(ctx, []CallLogEntry{bad}); err != nil {
		t.Fatal(err)
	}
}

// ADR-467（迁移 0064）：call_log 记录错误消息与 details.reason，空串写为 NULL。
func TestWriteCallLogsErrorMessageAndReason(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	trace := uniq("trm")
	entries := []CallLogEntry{
		{ID: uuid.Must(uuid.NewV7()), At: time.Now().UTC(), Channel: contract.ChannelUI, CapabilityID: "crm.a.nope", Outcome: "error",
			ErrorCode: "not_found", ErrorMessage: "能力 crm.a.nope 不存在", ErrorReason: "capability_not_found", TraceID: trace},
		{ID: uuid.Must(uuid.NewV7()), At: time.Now().UTC(), Channel: contract.ChannelUI, CapabilityID: "crm.a.x", Outcome: "ok", TraceID: trace},
	}
	if err := e.svc.WriteCallLogs(ctx, entries); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND error_message = '能力 crm.a.nope 不存在'
AND error_reason = 'capability_not_found'`, trace); n != 1 {
		t.Fatal("应写入 error_message 与 error_reason")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.call_log WHERE trace_id = $1 AND outcome = 'ok' AND error_message IS NULL AND error_reason IS NULL`, trace); n != 1 {
		t.Fatal("空值应写为 NULL")
	}
}

func TestIsServiceAccount(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("svc"))
	if ok, err := e.svc.IsServiceAccount(ctx, u); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	e.exec(t, `UPDATE platform.users SET is_service = true WHERE id = $1`, u)
	if ok, err := e.svc.IsServiceAccount(ctx, u); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, err := e.svc.IsServiceAccount(ctx, uuid.New()); ok || err != nil {
		t.Fatalf("不存在: %v %v", ok, err)
	}
}

func TestAppStates(t *testing.T) {
	info := &fakeAppInfo{stage: map[string]string{}, decide: map[string]contract.ConfirmPolicy{}}
	e := newTestEnv(t, func(d *Deps) { d.Apps = info })
	ctx := context.Background()
	app := e.env.NewApp(t)
	st := NewAppStates(e.svc)
	e.isolateSettings(t, SettingClientPolicy)
	s, err := st.AppState(ctx, app)
	if err != nil || s.Status != AppActive || s.MCPStage != StageReadonly || s.ApprovalDecideConfirm != contract.ConfirmHuman {
		t.Fatalf("默认: %+v %v", s, err)
	}
	if _, err := st.AppState(ctx, "nosuchapp"); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在: %v", err)
	}
	// 缓存：改库后不失效时仍是旧值
	e.exec(t, `UPDATE platform.app SET status = 'disabled' WHERE key = $1`, app)
	info.stage[app], info.decide[app] = StageWrite, contract.ConfirmNone
	if s, _ := st.AppState(ctx, app); s.Status != AppActive {
		t.Fatal("应使用缓存")
	}
	st.HandleEvent(store.Event{Type: store.EventAppStatus, App: app})
	if s, _ := st.AppState(ctx, app); s.Status != AppDisabled || s.MCPStage != StageWrite || s.ApprovalDecideConfirm != contract.ConfirmNone {
		t.Fatalf("失效后: %+v", s)
	}
	// v2：测试环境状态（第 6.20.1 节）；测试环境的 app_status 事件同样使该应用失效
	if s, _ := st.AppState(ctx, app); s.TestEnvStatus != "none" {
		t.Fatalf("默认测试环境状态: %+v", s)
	}
	e.exec(t, `UPDATE platform.app SET test_env_status = 'ready' WHERE key = $1`, app)
	st.HandleEvent(store.Event{Type: store.EventAppStatus, App: app, Env: "test", Status: "ready"})
	if s, _ := st.AppState(ctx, app); s.TestEnvStatus != "ready" {
		t.Fatalf("测试环境状态: %+v", s)
	}

	// 客户端策略
	if s, err := st.ClientStageLimit(ctx, "agent-x", app); s != StageWrite || err != nil {
		t.Fatalf("无策略: %s %v", s, err)
	}
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingClientPolicy,
		"value": map[string]any{"agent-x": map[string]any{"maxStage": "readonly", "apps": []string{"crm"}}}})
	if s, _ := st.ClientStageLimit(ctx, "agent-x", app); s != StageWrite {
		t.Fatal("未失效时应使用缓存")
	}
	st.HandleEvent(store.Event{Type: store.EventSettingsChanged, Key: SettingClientPolicy})
	if s, _ := st.ClientStageLimit(ctx, "agent-x", app); s != StageOff {
		t.Fatalf("不在允许列表: %s", s)
	}
	if s, _ := st.ClientStageLimit(ctx, "agent-x", "crm"); s != StageReadonly {
		t.Fatalf("允许列表: %s", s)
	}
	st.InvalidateAll()
}

func TestRunInstance(t *testing.T) {
	e := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	id := uuid.New()
	in := store.Instance{ID: id.String(), Hostname: "h1", Version: "test", Roles: []string{"api"}, StartedAt: time.Now()}
	done := make(chan error, 1)
	go func() { done <- e.svc.RunInstance(ctx, in, 20*time.Millisecond) }()
	deadline := time.Now().Add(5 * time.Second)
	var first time.Time
	for time.Now().Before(deadline) {
		var seen []time.Time
		e.platformTx(t, func(ctx context.Context, tx pgxTx) error {
			return scanTimes(ctx, tx, `SELECT last_seen FROM platform.instance WHERE id = $1`, id, &seen)
		})
		if len(seen) == 1 {
			if first.IsZero() {
				first = seen[0]
			} else if seen[0].After(first) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if first.IsZero() {
		t.Fatal("实例未登记")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.instance WHERE id = $1`, id); n != 0 {
		t.Fatal("退出时应删除实例行")
	}
}
