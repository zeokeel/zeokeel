package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// seedRuntimeBridgeTask 插入一个带自定义 allowedCaps/origin/state 的任务（用于桥注入与 Principal 字段测试）。
func (e *testEnv) seedRuntimeBridgeTask(t *testing.T, user uuid.UUID, state string, allowedCaps []string, origin string) uuid.UUID {
	t.Helper()
	if origin == "" {
		origin = string(contract.AgentOriginUserDirective)
	}
	caps, err := json.Marshal(allowedCaps)
	require.NoError(t, err)
	conv := uuid.Must(uuid.NewV7())
	task := uuid.Must(uuid.NewV7())
	source := `["console_input"]`
	if origin == string(contract.AgentOriginAutonomous) {
		source = `["scheduled"]` // 自动任务来源；origin=autonomous 时允许任意合法 source
	}
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, $3, 0, now(), now(), 'personal')`, conv, user, "桥测试会话 "+uniq("conv"))
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, session_id, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb, '{}'::jsonb, $8, $9, now(), now())`,
		task, conv, user, "桥测试任务 "+uniq("task"), origin, source, string(caps), state, uuid.Must(uuid.NewV7()))
	return task
}

func envMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// TestRuntimeBridgeExecLifecycleAndProxyEnv 覆盖：ExecRuntime 执行前 EnsureTask（传 HostUID/allowedCaps/origin）→
// 注入 sandbox.BridgeMount（token/socket）→ 执行结束 ReleaseTask；HTTP_PROXY/HTTPS_PROXY/NO_PROXY 注入（调用方优先）；
// 桥准备失败不执行命令；清理失败记 warning；终态任务释放遗留桥；无桥/无代理配置时不注入。
func TestRuntimeBridgeExecLifecycleAndProxyEnv(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		st.EgressProxyURL = "http://10.200.0.1:3128"
		st.EgressNoProxy = "127.0.0.1,localhost,internal.example.com"
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-br"))
	caps := []string{"crm.customer.create", "platform.user.me"}
	task := e.seedRuntimeBridgeTask(t, user, "running", caps, string(contract.AgentOriginAutonomous))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	br := e.svc.runtimeBridge().(*fakeRuntimeBridge)

	// 1) 正常执行：调用方显式 HTTP_PROXY 优先；其余代理变量由可配置地址注入；桥信息写入 ExecRequest。
	res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{
		UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user,
		Command: []string{"echo", "hi"}, Env: []string{"HTTP_PROXY=http://caller-proxy:8888", "FOO=bar"},
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, eng.execs, 1)
	req := eng.execs[0]
	require.NotNil(t, req.Bridge, "带 TaskID 且注入 RuntimeBridge 时应注入桥挂载")
	assert.Equal(t, task.String(), req.Bridge.TaskID)
	assert.Equal(t, "/tmp/zeokeel-fake-bridge/"+task.String()+".sock", req.Bridge.SocketHostPath)
	assert.True(t, strings.HasPrefix(req.Bridge.Token, "tok-"), "token 应为桥适配器返回值: %q", req.Bridge.Token)

	ensured, released, taskIDs := br.snapshot()
	require.Len(t, ensured, 1)
	assert.Equal(t, task, ensured[0].TaskID)
	assert.Equal(t, uint32(rt.HostUID), ensured[0].HostUID, "桥按任务所属运行时 host_uid 绑定（SO_PEERCRED/socket 属主）")
	assert.Equal(t, caps, ensured[0].AllowedCaps, "桥权限=任务卡 allowedCaps")
	assert.Equal(t, string(contract.AgentOriginAutonomous), ensured[0].Origin, "AgentOrigin=任务 origin")
	assert.Equal(t, []uuid.UUID{task}, released, "执行结束立即 ReleaseTask（RemoveTask + 清理 socket）")
	assert.Empty(t, taskIDs, "执行结束后不应残留桥任务")

	env := envMap(req.Env)
	assert.Equal(t, "http://caller-proxy:8888", env["HTTP_PROXY"], "调用方显式同名变量优先，不被覆盖")
	assert.Equal(t, "http://10.200.0.1:3128", env["HTTPS_PROXY"])
	assert.Equal(t, "http://10.200.0.1:3128", env["http_proxy"])
	assert.Equal(t, "http://10.200.0.1:3128", env["https_proxy"])
	assert.Equal(t, "127.0.0.1,localhost,internal.example.com", env["NO_PROXY"])
	assert.Equal(t, "127.0.0.1,localhost,internal.example.com", env["no_proxy"])
	assert.Equal(t, "bar", env["FOO"])
	// 审计不记录 Env/代理地址/token（审计 args 仅命令摘要/退出码/输出摘要等）。
	var argsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND result_summary->>'execId' = $1`, res.ExecID.String()).Scan(&argsB)
	})
	assert.NotContains(t, string(argsB), "10.200.0.1")
	assert.NotContains(t, string(argsB), "caller-proxy")
	assert.NotContains(t, string(argsB), req.Bridge.Token, "审计不得记录桥 token")
	assert.NotContains(t, string(argsB), `"env"`)
	// 任务→运行时绑定仍生效。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND user_runtime_id = $2`, task, rt.ID))

	// 2) 第二次执行（未覆盖）：注入默认/配置代理；Ensure/Release 再次成对。
	res2, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "hi2"}})
	require.NoError(t, err)
	require.NotNil(t, res2)
	require.Len(t, eng.execs, 2)
	env2 := envMap(eng.execs[1].Env)
	assert.Equal(t, "http://10.200.0.1:3128", env2["HTTP_PROXY"])
	assert.Equal(t, "127.0.0.1,localhost,internal.example.com", env2["NO_PROXY"])
	assert.Len(t, func() []uuid.UUID { _, r, _ := br.snapshot(); return r }(), 2)

	// 3) 桥准备失败：不执行命令（eng.execs 不增加）、不写执行结果、返回 unavailable（已知失败，无副作用）。
	br.ensureError(errors.New("桥 socket 目录不可写"))
	execsBefore := len(eng.execs)
	rowsBefore := e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE task_id = $1`, task)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "must-not-run"}})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "准备任务调用桥失败")
	assert.NotEmpty(t, ce.Hint)
	assert.Equal(t, execsBefore, len(eng.execs), "桥准备失败不得执行沙箱命令")
	assert.Equal(t, rowsBefore, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE task_id = $1`, task))
	br.ensureError(nil)

	// 4) 桥清理失败：执行结果仍返回并落库；warning 记录清理失败（由 Reap/GC 兜底），不阻断主流程。
	br.releaseError(errors.New("RemoveTask 失败"))
	res3, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "hi3"}})
	require.NoError(t, err)
	require.NotNil(t, res3)
	assert.Contains(t, strings.Join(res3.Warnings, "；"), "任务调用桥清理失败")
	br.releaseError(nil)

	// 5) 终态任务：拒绝执行，并顺手释放可能遗留的桥（幂等清理）；不调用 EnsureTask。
	e.exec(t, `UPDATE platform.agent_task SET state = 'done' WHERE id = $1`, task)
	br.seedTask(task) // 模拟异常遗留桥
	ensuredBefore, _, _ := br.snapshot()
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "terminal"}})
	ce = asErr(t, err)
	assert.Equal(t, contract.CodeConflict, ce.Code)
	assert.Contains(t, ce.Message, "终态")
	ensured, released, _ = br.snapshot()
	assert.Len(t, ensured, len(ensuredBefore), "终态任务不应再 EnsureTask")
	assert.Equal(t, task, released[len(released)-1], "终态拒绝时应释放遗留桥")
	e.exec(t, `UPDATE platform.agent_task SET state = 'running' WHERE id = $1`, task)

	// 6) 未注入桥：不要求桥、不注入 Bridge；代理 env 仍按配置注入。
	e.svc.SetRuntimeBridge(nil)
	resNoBridge, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "nobridge"}})
	require.NoError(t, err)
	require.NotNil(t, resNoBridge)
	lastReq := eng.execs[len(eng.execs)-1]
	assert.Nil(t, lastReq.Bridge, "未注入 RuntimeBridge 时不应注入桥挂载")
	assert.Equal(t, "http://10.200.0.1:3128", envMap(lastReq.Env)["HTTP_PROXY"])
}

// TestRuntimeExecProxyEnvOptional 覆盖未配置代理地址时不注入任何 HTTP(S)_PROXY/NO_PROXY（默认零行为变化）。
func TestRuntimeExecProxyEnvOptional(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-noproxy"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"echo", "x"}, Env: []string{"KEEP=1"}})
	require.NoError(t, err)
	require.Len(t, eng.execs, 1)
	env := envMap(eng.execs[0].Env)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy"} {
		_, ok := env[k]
		assert.False(t, ok, "未配置 EgressProxyURL 时不应注入 %s", k)
	}
	assert.Equal(t, "1", env["KEEP"])
	// EgressProxyURL 配置非法（非 http/https / 带凭据）：RuntimeSettings.Validate 拒绝（引擎构造即失败）。
	bad := DefaultRuntimeSettings()
	bad.EgressProxyURL = "socks5://127.0.0.1:1080"
	require.Error(t, bad.Validate())
	bad.EgressProxyURL = "http://user:pass@proxy:3128"
	require.Error(t, bad.Validate())
	bad.EgressProxyURL = "http://10.200.0.1:3128/path"
	require.Error(t, bad.Validate())
	good := DefaultRuntimeSettings()
	good.EgressProxyURL = "http://10.200.0.1:3128"
	require.NoError(t, good.Validate())
}

// TestRuntimeBridgeStopResetExpireReleases 覆盖 stop/reset/expire 释放绑定任务的桥（与出网代理一起清理）。
func TestRuntimeBridgeStopResetExpireReleases(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-brrel"))
	br := e.svc.runtimeBridge().(*fakeRuntimeBridge)

	ensure := func() *UserRuntime {
		rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
		require.NoError(t, err)
		return rt
	}
	execOn := func(rt *UserRuntime, task uuid.UUID) {
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "x"}})
		require.NoError(t, err)
	}
	// stop：绑定任务被停代理 + 释放桥。
	rtStop := ensure()
	taskStop := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtStop, taskStop)
	_, err := e.svc.StopRuntime(ctx, rtStop.ID, &user)
	require.NoError(t, err)
	_, released, _ := br.snapshot()
	assert.Contains(t, released, taskStop, "stop 运行时应释放绑定任务的桥")
	assert.Contains(t, eng.proxyStopped, taskStop, "stop 运行时仍应停止绑定任务的出网代理")

	// reset：绑定任务被释放桥。
	rtReset := ensure()
	taskReset := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtReset, taskReset)
	_, err = e.svc.ResetRuntime(ctx, rtReset.ID, &user)
	require.NoError(t, err)
	_, released, _ = br.snapshot()
	assert.Contains(t, released, taskReset, "reset 运行时应释放绑定任务的桥")

	// expire（TTL）：绑定任务被释放桥。
	rtExp := ensure()
	taskExp := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	execOn(rtExp, taskExp)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, rtExp.ID)
	n, err := e.svc.ExpireRuntimes(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	_, released, _ = br.snapshot()
	assert.Contains(t, released, taskExp, "TTL 过期清理应释放绑定任务的桥")
	assert.Contains(t, eng.proxyStopped, taskExp)

	// 未绑定任务不受影响：直接为独立任务 seed 桥并确认 stop/expire 不误释放。
	other := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, "")
	br.seedTask(other)
	rtOther := ensure()
	execOn(rtOther, e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create"}, ""))
	_, err = e.svc.StopRuntime(ctx, rtOther.ID, &user)
	require.NoError(t, err)
	_, released, taskIDs := br.snapshot()
	assert.NotContains(t, released, other, "未绑定到该运行时的任务桥不应被误释放")
	assert.Contains(t, taskIDs, other)
}

// TestLoadBridgeTaskAndReap 覆盖 Handler 二次校验数据源 LoadBridgeTask（归属/状态/allowedCaps/origin/终态）与
// ReapRuntimeBridges（清理终态/已删除任务的遗留桥；不误伤活跃任务）。
func TestLoadBridgeTaskAndReap(t *testing.T) {
	e, _ := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-load"))
	br := e.svc.runtimeBridge().(*fakeRuntimeBridge)

	active := e.seedRuntimeBridgeTask(t, user, "running", []string{"crm.customer.create", "platform.user.me"}, string(contract.AgentOriginAutonomous))
	info, err := e.svc.LoadBridgeTask(ctx, active)
	require.NoError(t, err)
	assert.Equal(t, active, info.TaskID)
	assert.Equal(t, user, info.UserID)
	assert.Equal(t, "running", info.State)
	assert.Equal(t, string(contract.AgentOriginAutonomous), info.Origin)
	assert.Equal(t, []string{"crm.customer.create", "platform.user.me"}, info.AllowedCaps)
	assert.Nil(t, info.RuntimeID)
	assert.False(t, info.Terminal)

	// 终态任务：Terminal=true（Handler 应拒绝）。
	doneTask := e.seedRuntimeBridgeTask(t, user, "done", []string{"crm.customer.create"}, "")
	info, err = e.svc.LoadBridgeTask(ctx, doneTask)
	require.NoError(t, err)
	assert.True(t, info.Terminal)
	// 不存在任务：not_found；空 ID：invalid_input。
	_, err = e.svc.LoadBridgeTask(ctx, uuid.Must(uuid.NewV7()))
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.svc.LoadBridgeTask(ctx, uuid.Nil)
	wantCode(t, err, contract.CodeInvalidInput)

	// Reap：登记 active（活跃）、doneTask（终态）、ghost（不存在）三个桥 → 只清理后两个。
	br.seedTask(active)
	br.seedTask(doneTask)
	ghost := uuid.Must(uuid.NewV7())
	br.seedTask(ghost)
	reaped, err := e.svc.ReapRuntimeBridges(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, reaped)
	_, released, taskIDs := br.snapshot()
	assert.ElementsMatch(t, []uuid.UUID{doneTask, ghost}, released)
	assert.Equal(t, []uuid.UUID{active}, taskIDs, "活跃任务的桥不得被回收")
	// 没有桥适配器 / 或不支持 ListTaskIDs：Reap 为 no-op。
	e.svc.SetRuntimeBridge(nil)
	n, err := e.svc.ReapRuntimeBridges(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}
