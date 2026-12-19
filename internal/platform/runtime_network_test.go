package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// fakeNetworkEngine 在 fakeRuntimeEngine 之上实现 RuntimeNetwork + RuntimeNetworkLister（任务 task-20 平台侧单元测试）：
// 记录 Ensure/Release 调用并按 /30 + 端口对规则生成合法 NetPlan；可用性/错误可注入以验证回退与告警路径。
type fakeNetworkEngine struct {
	*fakeRuntimeEngine
	nMu       sync.Mutex
	available bool
	reason    string
	ensureErr error
	plans     map[uuid.UUID]*RuntimeNetworkEndpoint
	labels    map[uuid.UUID]string
	ensured   []fakeNetEnsure
	released  []uuid.UUID
	next      int

	// 孤儿清理（RuntimeNetworkOrphanCleaner）：记录调用/可注入返回/错误。
	cleanupCalls int
	cleanupErr   error
	orphans      sandbox.OrphanNetworks
}

type fakeNetEnsure struct {
	RuntimeID uuid.UUID
	TaskLabel string
}

func newFakeNetworkEngine(eng *fakeRuntimeEngine, available bool, reason string) *fakeNetworkEngine {
	return &fakeNetworkEngine{
		fakeRuntimeEngine: eng, available: available, reason: reason,
		plans: map[uuid.UUID]*RuntimeNetworkEndpoint{}, labels: map[uuid.UUID]string{},
	}
}

func (f *fakeNetworkEngine) NetworkAvailable() (bool, string) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	return f.available, f.reason
}

func (f *fakeNetworkEngine) setEnsureErr(err error) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	f.ensureErr = err
}

// seedNetwork 直接登记一个"遗留"会话网络（不经过 Ensure），供 ReapRuntimeNetworks 测试。
func (f *fakeNetworkEngine) seedNetwork(runtimeID uuid.UUID, label string) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	ep := f.plan(runtimeID, f.next)
	f.next++
	f.plans[runtimeID] = ep
	f.labels[runtimeID] = label
}

func (f *fakeNetworkEngine) plan(runtimeID uuid.UUID, slot int) *RuntimeNetworkEndpoint {
	third := slot / 64
	fourth := (slot % 64) * 4
	host := fmt.Sprintf("10.250.%d.%d", third, fourth+1)
	guest := fmt.Sprintf("10.250.%d.%d", third, fourth+2)
	pp := 26000 + slot*2
	plan := &sandbox.NetPlan{
		RuntimeID: runtimeID.String(), BlockIndex: slot,
		HostVeth: fmt.Sprintf("zeokeel-h%04x", slot), GuestVeth: fmt.Sprintf("zeokeel-g%04x", slot),
		HostIP: host, GuestIP: guest, GatewayIP: host, PrefixLen: 30,
		ProxyPort: pp, TransparentPort: pp + 1,
		ProxyListenAddr: host + ":" + fmt.Sprint(pp), TransparentListenAddr: host + ":" + fmt.Sprint(pp+1),
		ProxyURL: "http://" + host + ":" + fmt.Sprint(pp), NFTTable: fmt.Sprintf("zeokeel_%04x", slot),
	}
	return &RuntimeNetworkEndpoint{ProxyURL: plan.ProxyURL, ProxyPort: pp, TransparentPort: pp + 1, Network: plan}
}

func (f *fakeNetworkEngine) EnsureRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID, taskLabel string) (*RuntimeNetworkEndpoint, error) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	f.ensured = append(f.ensured, fakeNetEnsure{RuntimeID: runtimeID, TaskLabel: taskLabel})
	if !f.available {
		return nil, runtimeNetworkUnavailable("强制出网网络接入不可用："+f.reason, "fake 不可用")
	}
	if f.ensureErr != nil {
		return nil, runtimeNetworkUnavailable(f.ensureErr.Error(), "fake 注入失败")
	}
	if ep, ok := f.plans[runtimeID]; ok {
		f.labels[runtimeID] = taskLabel
		cp := *ep
		nw := *ep.Network
		cp.Network = &nw
		return &cp, nil
	}
	ep := f.plan(runtimeID, f.next)
	f.next++
	f.plans[runtimeID] = ep
	f.labels[runtimeID] = taskLabel
	cp := *ep
	nw := *ep.Network
	cp.Network = &nw
	return &cp, nil
}

func (f *fakeNetworkEngine) ReleaseRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID) error {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	f.released = append(f.released, runtimeID)
	delete(f.plans, runtimeID)
	delete(f.labels, runtimeID)
	return nil
}

// CleanupOrphanNetworks 实现 RuntimeNetworkOrphanCleaner（fake）：记录调用并返回注入的孤儿对象/错误。
func (f *fakeNetworkEngine) CleanupOrphanNetworks(ctx context.Context) (sandbox.OrphanNetworks, error) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	f.cleanupCalls++
	return f.orphans, f.cleanupErr
}

func (f *fakeNetworkEngine) ListRuntimeNetworkIDs() []uuid.UUID {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	out := make([]uuid.UUID, 0, len(f.plans))
	for id := range f.plans {
		out = append(out, id)
	}
	return out
}

func (f *fakeNetworkEngine) snapshot() (ensured []fakeNetEnsure, released []uuid.UUID, ids []uuid.UUID, labels map[uuid.UUID]string) {
	f.nMu.Lock()
	defer f.nMu.Unlock()
	ensured = append([]fakeNetEnsure(nil), f.ensured...)
	released = append([]uuid.UUID(nil), f.released...)
	for id := range f.plans {
		ids = append(ids, id)
	}
	labels = make(map[uuid.UUID]string, len(f.labels))
	for k, v := range f.labels {
		labels[k] = v
	}
	return
}

// runtimeExecAuditArgs 读取某次执行的 platform.runtime.exec 审计参数（验证告警入审计、且不记录代理地址/token）。
func runtimeExecAuditArgs(t *testing.T, e *testEnv, execID uuid.UUID) map[string]any {
	t.Helper()
	var argsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND result_summary->>'execId' = $1`, execID.String()).Scan(&argsB)
	})
	var m map[string]any
	require.NoError(t, json.Unmarshal(argsB, &m))
	return m
}

// TestRuntimeNetworkExecProxyEnvAndFallback 覆盖平台侧默认网络接入（task-20）：
//   - 网络可用：ExecRuntime 调 EnsureRuntimeNetwork（taskLabel=TaskID；无 TaskID 用运行时 ID）；请求携带 NetPlan；
//     HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>（优先于全局 proxy_url）；调用方显式 Env 仍优先；告警为空；
//   - 不可用/接线失败/显式 off：回退环回代理模式（不阻断命令），HTTP_PROXY 用全局 proxy_url 或为空，执行结果与审计
//     均带"回退环回代理模式"告警（不得声称强制重定向）。
func TestRuntimeNetworkExecProxyEnvAndFallback(t *testing.T) {
	lockHostNetwork(t) // 宿主测试网段跨进程串行（ADR-463 拆分后）
	ctx := context.Background()

	// ---- 1) 可用：网关 HTTP_PROXY 优先、调用方优先、任务标签切换 ----
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		st.EgressProxyURL = "http://10.200.0.1:3128"
		st.EgressNoProxy = "localhost,internal.example.com"
		st.EgressNetworkMode = "auto"
	})
	fne := newFakeNetworkEngine(eng, true, "")
	e.svc.SetRuntimeEngine(fne)
	user := e.seedUser(t, uniq("rt-net"))
	task := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)

	res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"echo", "hi"}})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Empty(t, res.Warnings, "网络接入成功且桥清理成功时不应有回退告警")
	ensured, _, ids, labels := fne.snapshot()
	require.Len(t, ensured, 1)
	assert.Equal(t, rt.ID, ensured[0].RuntimeID)
	assert.Equal(t, task.String(), ensured[0].TaskLabel, "TaskID 执行应以任务 ID 作为出网聚合归属标签")
	assert.Contains(t, ids, rt.ID)
	assert.Equal(t, task.String(), labels[rt.ID])
	require.Len(t, eng.execs, 1)
	req := eng.execs[0]
	require.NotNil(t, req.Network, "网络可用时 ExecRequest 应携带 NetPlan")
	assert.Equal(t, "10.250.0.1", req.Network.GatewayIP)
	assert.Equal(t, "10.250.0.2", req.Network.GuestIP)
	assert.Equal(t, 30, req.Network.PrefixLen)
	env := envMap(req.Env)
	planURL := "http://10.250.0.1:26000"
	assert.Equal(t, planURL, env["HTTP_PROXY"], "网络可用时 HTTP_PROXY 应指向每会话网关:ProxyPort（优先于全局 proxy_url）")
	assert.Equal(t, planURL, env["HTTPS_PROXY"])
	assert.Equal(t, planURL, env["http_proxy"])
	assert.Equal(t, planURL, env["https_proxy"])
	assert.Equal(t, "localhost,internal.example.com", env["NO_PROXY"])
	assert.Equal(t, "localhost,internal.example.com", env["no_proxy"])
	assert.NotEqual(t, "http://10.200.0.1:3128", env["HTTP_PROXY"], "全局 proxy_url 不应覆盖每会话网关地址")
	// 审计：不记录代理地址；无 warnings 键（成功接入）。
	auditArgs := runtimeExecAuditArgs(t, e, res.ExecID)
	_, hasWarn := auditArgs["warnings"]
	assert.False(t, hasWarn, "成功接入时审计不应带回退告警: %v", auditArgs["warnings"])
	auditJSON, _ := json.Marshal(auditArgs)
	assert.NotContains(t, string(auditJSON), "10.250.0.1", "审计不得记录网关代理地址")
	assert.NotContains(t, string(auditJSON), "10.200.0.1", "审计不得记录全局代理地址")

	// 调用方显式覆盖优先；未覆盖的 HTTPS_PROXY 仍指向网关。
	res, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{
		UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"echo", "hi2"},
		Env: []string{"HTTP_PROXY=http://caller-proxy:8888", "FOO=bar"},
	})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)
	require.Len(t, eng.execs, 2)
	env = envMap(eng.execs[1].Env)
	assert.Equal(t, "http://caller-proxy:8888", env["HTTP_PROXY"], "调用方显式 HTTP_PROXY 优先")
	assert.Equal(t, planURL, env["HTTPS_PROXY"], "未覆盖的 HTTPS_PROXY 仍指向网关")
	assert.Equal(t, "bar", env["FOO"])
	assert.Equal(t, planURL, env["http_proxy"], "小写 http_proxy 未被调用方覆盖，应注入网关地址")

	// 无 TaskID 执行：以运行时 ID 作为聚合占位标签；同一运行时复用规划与端口。
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"echo", "no-task"}})
	require.NoError(t, err)
	ensured, _, _, labels = fne.snapshot()
	require.Len(t, ensured, 3)
	assert.Equal(t, rt.ID.String(), ensured[2].TaskLabel, "无 TaskID 执行以运行时 ID 为占位标签")
	assert.Equal(t, rt.ID.String(), labels[rt.ID])
	require.Len(t, eng.execs, 3)
	require.NotNil(t, eng.execs[2].Network)
	assert.Equal(t, planURL, envMap(eng.execs[2].Env)["HTTP_PROXY"])
	assert.Equal(t, "10.250.0.1", eng.execs[2].Network.GatewayIP, "同运行时复用同一 NetPlan/端口")

	// 再次带 TaskID：标签切回任务；规划不变。
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"echo", "task-again"}})
	require.NoError(t, err)
	ensured, _, _, labels = fne.snapshot()
	require.Len(t, ensured, 4)
	assert.Equal(t, task.String(), ensured[3].TaskLabel)
	assert.Equal(t, task.String(), labels[rt.ID])
	require.Len(t, eng.execs, 4)
	assert.Equal(t, "10.250.0.1", eng.execs[3].Network.GatewayIP)

	// ---- 2) 无权限/不可用：回退环回模式 + 告警（结果与审计）；HTTP_PROXY 回退全局 proxy_url ----
	e2, eng2 := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		st.EgressProxyURL = "http://10.200.0.1:3128"
		st.EgressNoProxy = "localhost"
		st.EgressNetworkMode = "auto"
	})
	fne2 := newFakeNetworkEngine(eng2, false, "缺少 CAP_NET_ADMIN（CapEff 未包含 bit 12）")
	e2.svc.SetRuntimeEngine(fne2)
	user2 := e2.seedUser(t, uniq("rt-net-fb"))
	task2 := e2.seedRuntimeBridgeTask(t, user2, "running", []string{"crm.customer.create"}, "")
	rt2, err := e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user2, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	res2, err := e2.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user2, RuntimeID: &rt2.ID, TaskID: &task2, Actor: &user2, Command: []string{"echo", "fallback"}})
	require.NoError(t, err, "网络不可用时不应阻断命令执行（回退环回模式）")
	require.Len(t, eng2.execs, 1)
	assert.Nil(t, eng2.execs[0].Network, "回退时 ExecRequest 不应携带 NetPlan")
	env2 := envMap(eng2.execs[0].Env)
	assert.Equal(t, "http://10.200.0.1:3128", env2["HTTP_PROXY"], "回退环回模式时 HTTP_PROXY 用全局 proxy_url")
	assert.Equal(t, "http://10.200.0.1:3128", env2["HTTPS_PROXY"])
	assert.Equal(t, "localhost", env2["NO_PROXY"])
	require.NotEmpty(t, res2.Warnings, "回退环回模式必须产生告警")
	foundFallback := false
	for _, w := range res2.Warnings {
		if strings.Contains(w, "已回退环回代理模式") && strings.Contains(w, "缺少 CAP_NET_ADMIN") {
			foundFallback = true
		}
	}
	assert.True(t, foundFallback, "告警应说明回退原因: %v", res2.Warnings)
	// 审计带 warnings；不记录代理地址。
	args2 := runtimeExecAuditArgs(t, e2, res2.ExecID)
	wsAny, ok := args2["warnings"]
	require.True(t, ok, "回退告警应写入审计 args.warnings")
	wsJSON, _ := json.Marshal(wsAny)
	assert.Contains(t, string(wsJSON), "已回退环回代理模式")
	args2JSON, _ := json.Marshal(args2)
	assert.NotContains(t, string(args2JSON), "10.200.0.1", "审计不得记录代理地址")
	ensured2, _, _, _ := fne2.snapshot()
	assert.Empty(t, ensured2, "NetworkAvailable=false 时不应调用 EnsureRuntimeNetwork")

	// ---- 3) 接线失败（EnsureRuntimeNetwork 返回错误）：回退 + 告警；HTTP_PROXY 用全局地址 ----
	fne3 := newFakeNetworkEngine(eng2, true, "")
	fne3.setEnsureErr(errors.New("监听会话显式出网代理（10.250.0.1:26000）失败：address already in use"))
	e2.svc.SetRuntimeEngine(fne3)
	rt3, err := e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user2, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	task3 := e2.seedRuntimeBridgeTask(t, user2, "running", []string{"crm.customer.create"}, "")
	res3, err := e2.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user2, RuntimeID: &rt3.ID, TaskID: &task3, Actor: &user2, Command: []string{"echo", "fallback2"}})
	require.NoError(t, err, "网络接线失败不应阻断命令执行")
	require.Len(t, eng2.execs, 2)
	assert.Nil(t, eng2.execs[1].Network)
	assert.Equal(t, "http://10.200.0.1:3128", envMap(eng2.execs[1].Env)["HTTP_PROXY"])
	require.NotEmpty(t, res3.Warnings)
	joined := strings.Join(res3.Warnings, " | ")
	assert.Contains(t, joined, "已回退环回代理模式")
	assert.Contains(t, joined, "address already in use")
	ensured3, _, _, _ := fne3.snapshot()
	require.Len(t, ensured3, 1, "应先尝试 EnsureRuntimeNetwork 再回退")

	// ---- 4) 显式 off：不尝试 Ensure；回退告警说明 off；HTTP_PROXY 用全局地址 ----
	fne4 := newFakeNetworkEngine(eng2, false, "runtime.egress.network=off（已显式关闭网络强制重定向，仅 HTTP(S)_PROXY 注入）")
	e2.svc.SetRuntimeEngine(fne4)
	rt4, err := e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user2, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	task4 := e2.seedRuntimeBridgeTask(t, user2, "running", []string{"crm.customer.create"}, "")
	res4, err := e2.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user2, RuntimeID: &rt4.ID, TaskID: &task4, Actor: &user2, Command: []string{"echo", "off"}})
	require.NoError(t, err)
	require.NotEmpty(t, res4.Warnings)
	assert.Contains(t, strings.Join(res4.Warnings, " | "), "runtime.egress.network=off")
	require.Len(t, eng2.execs, 3)
	assert.Nil(t, eng2.execs[2].Network)
	assert.Equal(t, "http://10.200.0.1:3128", envMap(eng2.execs[2].Env)["HTTP_PROXY"])
	ensured4, _, _, _ := fne4.snapshot()
	assert.Empty(t, ensured4, "off 时不应调用 EnsureRuntimeNetwork")
}

// TestRuntimeNetworkStopResetExpireAndReap 覆盖会话网络释放时机：stop/reset/expire 释放监听与端口；
// ReapRuntimeNetworks 清理非 running 遗留/不存在运行时的网络，不误伤 running；引擎不支持时 no-op。
func TestRuntimeNetworkStopResetExpireAndReap(t *testing.T) {
	lockHostNetwork(t) // 宿主测试网段跨进程串行（ADR-463 拆分后）
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	fne := newFakeNetworkEngine(eng, true, "")
	e.svc.SetRuntimeEngine(fne)
	user := e.seedUser(t, uniq("rt-netrel"))

	ensure := func() *UserRuntime {
		rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
		require.NoError(t, err)
		return rt
	}
	execOn := func(rt *UserRuntime, task uuid.UUID) {
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "x"}})
		require.NoError(t, err)
	}

	// stop：释放会话网络。
	rtStop := ensure()
	taskStop := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtStop, taskStop)
	_, _, ids, _ := fne.snapshot()
	assert.Contains(t, ids, rtStop.ID)
	_, err := e.svc.StopRuntime(ctx, rtStop.ID, &user)
	require.NoError(t, err)
	_, released, ids, _ := fne.snapshot()
	assert.Contains(t, released, rtStop.ID, "stop 运行时应释放会话网络监听/端口")
	assert.NotContains(t, ids, rtStop.ID)

	// reset：释放旧网络；重置后再次执行会重新 Ensure（丢弃旧规划由引擎按需重建）。
	rtReset := ensure()
	taskReset := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtReset, taskReset)
	_, err = e.svc.ResetRuntime(ctx, rtReset.ID, &user)
	require.NoError(t, err)
	_, released, ids, _ = fne.snapshot()
	assert.Contains(t, released, rtReset.ID, "reset 运行时应释放会话网络")
	assert.NotContains(t, ids, rtReset.ID)

	// expire（TTL）：释放会话网络。
	rtExp := ensure()
	taskExp := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtExp, taskExp)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, rtExp.ID)
	n, err := e.svc.ExpireRuntimes(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	_, released, ids, _ = fne.snapshot()
	assert.Contains(t, released, rtExp.ID, "TTL 过期清理应释放会话网络")
	assert.NotContains(t, ids, rtExp.ID)

	// Reap：running 保留；终态（未走 stop 的遗留）与不存在运行时被清理。
	rtActive := ensure()
	taskActive := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtActive, taskActive)
	rtStale := ensure()
	taskStale := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtStale, taskStale)
	// 模拟异常遗留：直接把运行处置为终态（绕过 stop 释放路径）。
	e.exec(t, `UPDATE platform.user_runtime SET state = 'stopped' WHERE id = $1`, rtStale.ID)
	ghost := uuid.Must(uuid.NewV7())
	fne.seedNetwork(ghost, "ghost-task")
	// 孤儿清理（崩溃残留 veth/nft）：Reap 同时调用引擎 CleanupOrphanNetworks；返回的孤儿对象仅日志记录，不影响 released 计数。
	fne.nMu.Lock()
	fne.orphans = sandbox.OrphanNetworks{Veths: []string{"zeokeel-h00aa", "zeokeel-g00aa"}, NFTTables: []string{"zeokeel_00aa"}}
	fne.nMu.Unlock()
	reaped, err := e.svc.ReapRuntimeNetworks(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, reaped, "应回收终态遗留与不存在运行时（不误伤 running）")
	_, released, ids, _ = fne.snapshot()
	assert.ElementsMatch(t, []uuid.UUID{rtStale.ID, ghost}, released[len(released)-2:])
	assert.Contains(t, ids, rtActive.ID, "running 运行时的网络不得被 Reap 回收")
	assert.NotContains(t, ids, rtExp.ID, "expire 已释放的运行时不在持有列表")
	fne.nMu.Lock()
	cleanupCalls := fne.cleanupCalls
	fne.nMu.Unlock()
	assert.Equal(t, 1, cleanupCalls, "Reap 应调用引擎的孤儿网络清理（即使无持有网络/已释放）")

	// 孤儿清理失败：错误合并进 Reap 返回（cmd 告警/下轮重试），但不影响已释放计数；不误伤活动网络。
	fne.nMu.Lock()
	fne.cleanupErr = errors.New("清理孤儿网络对象失败：permission denied")
	fne.orphans = sandbox.OrphanNetworks{}
	fne.nMu.Unlock()
	reaped, err = e.svc.ReapRuntimeNetworks(ctx)
	require.Error(t, err, "孤儿清理失败应通过 Reap 返回错误")
	assert.Contains(t, err.Error(), "permission denied")
	assert.Equal(t, 0, reaped, "仅活动网络时 released 为 0；孤儿清理错误不影响释放逻辑")
	fne.nMu.Lock()
	fne.cleanupErr = nil
	cleanupCalls = fne.cleanupCalls
	fne.nMu.Unlock()
	assert.Equal(t, 2, cleanupCalls)
	_, _, ids, _ = fne.snapshot()
	assert.Contains(t, ids, rtActive.ID, "孤儿清理失败不应释放活动运行时网络")
	// 不支持 RuntimeNetworkOrphanCleaner 的引擎（普通 fakeRuntimeEngine）不调用清理。
	// 注：fakeNetworkEngine 同时实现 lister+cleaner；这里直接验证无引擎/无能力时 no-op。
	// 引擎不支持 RuntimeNetwork / 无引擎：Reap 为 no-op。
	e.svc.SetRuntimeEngine(eng) // 纯 fakeRuntimeEngine（不实现 RuntimeNetwork）
	n, err = e.svc.ReapRuntimeNetworks(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	e.svc.SetRuntimeEngine(nil)
	n, err = e.svc.ReapRuntimeNetworks(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

// TestSandboxEngineNetworkLifecycle 验证真实 SandboxEngine 的会话网络生命周期（不进入沙箱执行）：
// NetworkAvailable 依据 runtime.egress.network 与宿主前置；Ensure 幂等/任务标签切换保留规划；Release/Close 释放；
// off 模式不可用且 Ensure 返回 unavailable。需要 root+CAP_NET_ADMIN+ip/nft（IP_FREEBIND 绑定网关地址）；
// 无前置时 Skip（规划/命令/真实网络集成测试另覆盖，真实平台 E2E 见 runtime_network_real_test.go）。
func TestSandboxEngineNetworkLifecycle(t *testing.T) {
	lockHostNetwork(t) // 宿主测试网段跨进程串行（ADR-463 拆分后）
	if testing.Short() {
		t.Skip("short 模式跳过真实 SandboxEngine 网络监听生命周期测试")
	}
	base := t.TempDir()
	mkSettings := func(mode string) RuntimeSettings {
		st := DefaultRuntimeSettings()
		st.Enabled = true
		st.RootfsDir = filepath.Join(base, "rootfs")
		st.UsersDir = filepath.Join(base, "users")
		st.CgroupRoot = filepath.Join(base, "cgroup")
		st.BaseImage = runtimeFakeBaseImage
		st.OwnerInstance = uuid.Must(uuid.NewV7())
		st.EgressNetworkMode = mode
		useTestRuntimeNetwork(&st) // 独立网段与端口池，不与同机运行的实例冲突（ADR-249）
		return st
	}
	// off 模式：NetworkAvailable=false（不依赖宿主能力），Ensure 返回 unavailable。
	offEng, err := NewSandboxEngine(mkSettings("off"), nil, SandboxEngineOptions{DisableCgroup: true, NetworkNameTag: "pt"})
	require.NoError(t, err)
	defer func() { _ = offEng.Close(context.Background()) }()
	ok, reason := offEng.NetworkAvailable()
	assert.False(t, ok)
	assert.Contains(t, reason, "runtime.egress.network=off")
	_, err = offEng.EnsureRuntimeNetwork(context.Background(), uuid.Must(uuid.NewV7()), "t")
	wantCode(t, err, contract.CodeUnavailable)

	// auto 模式：无宿主前置（root/CAP_NET_ADMIN/ip/nft/IP_FREEBIND）时 Skip；有前置则验证监听生命周期。
	eng, err := NewSandboxEngine(mkSettings("auto"), nil, SandboxEngineOptions{DisableCgroup: true, NetworkNameTag: "pt"})
	require.NoError(t, err)
	defer func() { _ = eng.Close(context.Background()) }()
	ok, reason = eng.NetworkAvailable()
	if !ok {
		t.Skipf("宿主不具备默认 Exec 网络接入前置（root/CAP_NET_ADMIN/ip/nft），跳过 SandboxEngine 监听生命周期测试：%s", reason)
	}
	ctx := context.Background()
	rt := uuid.Must(uuid.NewV7())
	rt2 := uuid.Must(uuid.NewV7())
	ep1, err := eng.EnsureRuntimeNetwork(ctx, rt, "task-a")
	require.NoError(t, err)
	require.NotNil(t, ep1)
	require.NotNil(t, ep1.Network)
	assert.Equal(t, rt.String(), ep1.Network.RuntimeID)
	assert.Equal(t, testRuntimeGateway, ep1.Network.GatewayIP)
	assert.Equal(t, 30, ep1.Network.PrefixLen)
	assert.Equal(t, "http://"+ep1.Network.ProxyListenAddr, ep1.ProxyURL)
	assert.Equal(t, ep1.Network.ProxyPort, ep1.ProxyPort)
	assert.Equal(t, ep1.Network.TransparentPort, ep1.TransparentPort)
	assert.NotEqual(t, ep1.ProxyPort, ep1.TransparentPort)

	// 幂等：同 runtime 同标签复用同一端点；不同标签保留规划/端口（监听以新标签重启）。
	ep2, err := eng.EnsureRuntimeNetwork(ctx, rt, "task-a")
	require.NoError(t, err)
	assert.Equal(t, ep1.ProxyURL, ep2.ProxyURL)
	assert.Equal(t, ep1.Network.HostVeth, ep2.Network.HostVeth)
	ep3, err := eng.EnsureRuntimeNetwork(ctx, rt, "task-b")
	require.NoError(t, err)
	assert.Equal(t, ep1.ProxyURL, ep3.ProxyURL, "任务切换应保留 NetPlan 与端口")
	assert.Equal(t, ep1.Network.TransparentPort, ep3.TransparentPort)
	// 第二个运行时：独立 /30 与端口对。
	epOther, err := eng.EnsureRuntimeNetwork(ctx, rt2, "task-c")
	require.NoError(t, err)
	assert.NotEqual(t, ep1.ProxyURL, epOther.ProxyURL)
	assert.NotEqual(t, ep1.Network.HostVeth, epOther.Network.HostVeth)
	assert.ElementsMatch(t, []uuid.UUID{rt, rt2}, eng.ListRuntimeNetworkIDs())

	// Release：停止监听并释放规划（幂等）；之后可重新分配（端口可复用）。
	require.NoError(t, eng.ReleaseRuntimeNetwork(ctx, rt))
	assert.Equal(t, []uuid.UUID{rt2}, eng.ListRuntimeNetworkIDs())
	require.NoError(t, eng.ReleaseRuntimeNetwork(ctx, rt), "重复 Release 应幂等")
	require.NoError(t, eng.ReleaseRuntimeNetwork(ctx, uuid.Nil))
	epAgain, err := eng.EnsureRuntimeNetwork(ctx, rt, "task-d")
	require.NoError(t, err)
	assert.Equal(t, testRuntimeGateway, epAgain.Network.HostIP, "释放后应复用最小空闲块")
	assert.Equal(t, ep1.ProxyURL, epAgain.ProxyURL)
	// Close 后：网络监听全部释放；Ensure 返回 unavailable。
	require.NoError(t, eng.Close(ctx))
	assert.Empty(t, eng.ListRuntimeNetworkIDs())
	_, err = eng.EnsureRuntimeNetwork(ctx, uuid.Must(uuid.NewV7()), "x")
	wantCode(t, err, contract.CodeUnavailable)
}
