package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 第 15.7 节 Agent / 计费 / 沙箱指标在发生处打点（ADR-248）。

func TestMetricsBudgetRejection(t *testing.T) {
	m := billingUniqueMonth()
	now := m.Add(3 * time.Hour)
	fm := newFakeMetrics()
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now }; d.Metrics = fm })
	e.isolateSettings(t, SettingBillingEnforce, SettingBillingUserDailyLimit, SettingBillingCarryOverLimit, SettingBillingDefaultUserBudget, SettingBillingDefaultDeptBudget)
	e.billingEnsureAuditPartitions(t, now)
	e.billingUseDeployment(t)
	e.billingSetSetting(t, SettingBillingEnforce, "true")
	model := uniq("metric_model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": model, "inputPerMtok": 1, "outputPerMtok": 2})
	user := e.seedUser(t, uniq("metric_u"))

	_, err := e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: model, EstimateMicros: 100})
	wantCode(t, err, contract.CodeBudgetExceeded)
	_, err = e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "personal", ModelID: uniq("no_price"), EstimateMicros: 100})
	wantCode(t, err, contract.CodePriceMissing)
	_, err = e.billingReserveCall(t, BillingReserveInput{UserID: user, Purpose: "bad", ModelID: model, EstimateMicros: 100})
	wantCode(t, err, contract.CodeInvalidInput)
	assert.Equal(t, map[string]int{"org": 1, "price_missing": 1}, fm.rejects)
}

func TestMetricsSandboxExecAndEgress(t *testing.T) {
	fm := newFakeMetrics()
	e := newTestEnv(t, func(d *Deps) { d.Metrics = fm })
	eng := newRuntimeFakeEngine()
	e.svc.SetRuntimeEngine(eng)
	e.svc.SetRuntimeBridge(newRuntimeFakeBridge())
	ctx := context.Background()
	user := e.seedUser(t, uniq("metric-rt"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		return &sandbox.ExecResult{ExitCode: 3, StartedAt: time.Now(), EndedAt: time.Now(), Duration: time.Second}, nil
	})
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"false"}, Timeout: time.Second})
	require.NoError(t, err)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, Command: []string{"true"}, Timeout: time.Second})
	require.Error(t, err, "缺少 runtimeId 与 sessionId")
	assert.Equal(t, map[string]int{"nonzero": 1}, fm.execs, "参数错误不算一次命令执行")

	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: task.String(), Host: "api.example.com", Port: 443, RequestCount: 1, BytesOut: 100, BytesIn: 50},
		{TaskID: task.String(), Host: "api.example.com", Port: 443, RequestCount: 1, BytesOut: 10, BytesIn: 5},
	}))
	assert.Equal(t, int64(110), fm.egressOut)
	assert.Equal(t, int64(55), fm.egressIn)
}

func TestMetricsAgentTurn(t *testing.T) {
	fm := newFakeMetrics()
	e := newTestEnv(t, func(d *Deps) { d.Metrics = fm })
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好了"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}, model, &agentFakeInvoker{},
		func(in *CreateTaskInput) { in.AllowedCaps = []string{"crm.customer.query"} })
	res, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskDone, res.Task.State)
	assert.Equal(t, map[string]int{"done": 1}, fm.turns)
}

func TestAgentMetricGaugesAndSystemHealth(t *testing.T) {
	now := time.Now()
	e := newTestEnv(t)
	ctx := context.Background()
	before, beforeRT, err := e.svc.AgentMetricGauges(ctx)
	require.NoError(t, err)
	for _, st := range AgentTaskGaugeStates {
		_, ok := before[st]
		assert.True(t, ok, "状态 %s 必须有值（无任务时为 0）", st)
	}
	for _, st := range RuntimeGaugeStates {
		_, ok := beforeRT[st]
		assert.True(t, ok, "运行时状态 %s 必须有值", st)
	}
	user := e.seedUser(t, uniq("metric-g"))
	e.insertFileTask(t, user, "blocked", now, now, "")
	e.insertFileTask(t, user, "blocked", now.Add(-48*time.Hour), now.Add(-48*time.Hour), "") // 超出 24 小时窗口
	e.insertFileTask(t, user, "running", now, now, "")
	e.insertFileTask(t, user, "done", now, now, "")
	after, _, err := e.svc.AgentMetricGauges(ctx)
	require.NoError(t, err)
	assert.Equal(t, before["blocked"]+1, after["blocked"])
	assert.Equal(t, before["running"]+1, after["running"])
	_, hasDone := after["done"]
	assert.False(t, hasDone, "已结束的任务不计入 gauge")

	res := e.mustInvoke(t, e.admin, "platform.system.status", map[string]any{})
	h, ok := res["health"].(map[string]any)
	require.True(t, ok, "system.status 应包含 health 段：%v", res)
	a := h["assistant"].(map[string]any)
	assert.GreaterOrEqual(t, a["blocked24h"], float64(1))
	assert.GreaterOrEqual(t, a["done24h"], float64(1))
	assert.NotEmpty(t, a["status"])
	b := h["billing"].(map[string]any)
	assert.Contains(t, []any{"ok", "degraded"}, b["status"])
	r := h["runtime"].(map[string]any)
	assert.Equal(t, true, r["enabled"], "测试环境注入了 fake 运行时引擎")
	// ADR-270：运行环境卡给出磁盘配额是硬限制还是软限制
	assert.Equal(t, "measure", r["diskMode"])
	assert.Contains(t, r["diskReason"], "软限制")
}
