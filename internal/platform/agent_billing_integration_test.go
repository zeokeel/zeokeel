package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type agentFakeBillingModel struct{ model string }

func (b *agentFakeBillingModel) BillingModel(context.Context) (string, error) { return b.model, nil }

// agentFakeBillingBinding 同时实现 AgentBillingBinding：返回模型 ID + 冻结配置快照，验证运行时透传到 AgentModelRequest.Binding。
type agentFakeBillingBinding struct {
	model   string
	binding any
}

func (b *agentFakeBillingBinding) BillingModel(context.Context) (string, error) { return b.model, nil }
func (b *agentFakeBillingBinding) BillingBinding(context.Context) (string, any, error) {
	return b.model, b.binding, nil
}

func (e *testEnv) seedAgentBilling(t *testing.T, user uuid.UUID, budget string) {
	t.Helper()
	// 固定本用例的时钟：避免账期在播种与断言之间跨月（billingPeriodStart(time.Now()) 两次取到不同月）。
	now := time.Now().UTC()
	e.svc.d.Now = func() time.Time { return now }
	// 测试环境默认没有 deployment_id；计费 ORG 账户按部署 ID 派生，必须显式设置；测试结束恢复原值（避免污染共享库）。
	var oldDeploy string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT value #>> '{}' FROM platform.setting WHERE key = 'deployment_id'`).Scan(&oldDeploy)
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	})
	t.Cleanup(func() {
		if oldDeploy == "" {
			e.exec(t, `DELETE FROM platform.setting WHERE key = 'deployment_id'`)
		} else {
			e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('deployment_id', to_jsonb($1::text), now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, oldDeploy)
		}
	})
	e.exec(t, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('deployment_id', '"billing-test-deploy"'::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`)
	period := billingPeriodStart(now).Format("2006-01-02")
	orgID := e.billingDeploymentID(t)
	if orgID == uuid.Nil {
		t.Fatal("org account owner id nil")
	}
	e.billingSeedAccount(t, "org", orgID, period, "100000", "0", "0")
	e.billingSeedAccount(t, "user", user, period, budget, "0", "0")
	_ = e.billingAccountID(t, "org", orgID, period)
	_ = e.billingAccountID(t, "user", user, period)
}

// 审计/20.5.5：Agent 模型调用接入 usage_record 计费（预扣→按实际 usage 结算；预算不足/价目缺失失败关闭；失败释放预扣）。
func TestAgentModelBilling(t *testing.T) {
	t.Run("成功调用预扣并按实际结算", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-model")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2, "currency": "CNY"})

		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "100000")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("RunTask: state=%v err=%v taskErr=%+v", res.Task.State, err, res.Task.Error)
		}
		var modelGot, purpose, cost, reserved string
		var inTok, outTok int64
		var settled bool
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT model_id, purpose, input_tokens, output_tokens, settled, cost::text, reserved::text
FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&modelGot, &purpose, &inTok, &outTok, &settled, &cost, &reserved)
		})
		if mreq := model.request(t, 0); mreq.Model != modelID {
			t.Fatalf("模型调用应使用冻结的计费模型 %q: req.Model=%q", modelID, mreq.Model)
		}
		if modelGot != modelID || purpose != "personal" || inTok != 10 || outTok != 5 || !settled {
			t.Fatalf("usage_record 异常: model=%s purpose=%s in=%d out=%d settled=%v", modelGot, purpose, inTok, outTok, settled)
		}
		// 输入 1 元/百万 token、输出 2 元/百万 token：10*1 + 5*2 = 20 微元 = 0.000020 元。
		if cost != "0.000020" {
			t.Fatalf("cost = %s，want 0.000020", cost)
		}
		if reserved == "0.000000" || reserved == cost {
			t.Fatalf("预扣应按 prompt+maxTokens 估算且大于实际: reserved=%s cost=%s", reserved, cost)
		}
		// 账户占用已按实际结算回补（used == cost）。
		period := billingPeriodStart(e.svc.d.Now().UTC()).Format("2006-01-02")
		userAcct := e.billingAccountID(t, "user", task.UserID, period)
		if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE id = $1`, userAcct); got != "0.000020" {
			t.Fatalf("用户账户 used = %s，want 0.000020", got)
		}
	})
	t.Run("预算不足失败关闭且不调用模型", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-low")
		e.billingSetSetting(t, SettingBillingEnforce, "true") // 本用例验证拦截（ADR-196：默认只计量）
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应调用"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "0.000001")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		// ADR-308：余额不足先尝试收尾调用；余额连收尾都不够时不调用模型，直接 blocked + 业务化说明（可在调整预算后继续）。
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted ||
			!strings.Contains(res.Task.Error.Message, "管理员") {
			t.Fatalf("预算不足应 blocked budget_exhausted 且提示联系管理员: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 0 {
			t.Fatalf("预算不足不得调用模型: %d", model.callCount())
		}
		var n int
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&n)
		})
		if n != 0 {
			t.Fatalf("预扣失败不应落 usage_record: %d", n)
		}
	})
	t.Run("价目缺失失败关闭", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-no-price")
		e.billingSetSetting(t, SettingBillingEnforce, "true") // 本用例验证拦截（ADR-196：默认只计量）
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应调用"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "100000")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonModelUnavailable || !strings.Contains(res.Task.Error.Message, "没有生效价目") {
			t.Fatalf("价目缺失应 failed model_unavailable 且提示价目: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 0 {
			t.Fatalf("价目缺失不得调用模型: %d", model.callCount())
		}
	})
	t.Run("模型失败释放预扣（cost=0、账户回滚）", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-fail")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return nil, contract.Errorf(contract.CodeUnavailable, "模型暂不可用")
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "100000")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed {
			t.Fatalf("模型失败应 failed: %s", res.Task.State)
		}
		var cost string
		var settled bool
		var inTok, outTok int64
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT cost::text, settled, input_tokens, output_tokens FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&cost, &settled, &inTok, &outTok)
		})
		if cost != "0.000000" || !settled || inTok != 0 || outTok != 0 {
			t.Fatalf("失败释放应 cost=0/已结算/0 token: cost=%s settled=%v in=%d out=%d", cost, settled, inTok, outTok)
		}
		period := billingPeriodStart(e.svc.d.Now().UTC()).Format("2006-01-02")
		userAcct := e.billingAccountID(t, "user", task.UserID, period)
		if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE id = $1`, userAcct); got != "0.000000" {
			t.Fatalf("释放预扣后用户账户 used = %s，want 0", got)
		}
	})
	t.Run("配额结算失败时模型费用仍按实际入账（审计 H1）", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-quota-fail")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "100000")
		q := &agentFakeAtomicQuota{limit: 100000, settleErr: errors.New("quota db down")}
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || !strings.Contains(res.Task.Error.Message, "每日 token 用量") {
			t.Fatalf("配额结算失败应 failed: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		var cost string
		var inTok, outTok int64
		var settled bool
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT cost::text, settled, input_tokens, output_tokens FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&cost, &settled, &inTok, &outTok)
		})
		if cost != "0.000020" || !settled || inTok != 10 || outTok != 5 {
			t.Fatalf("配额失败不得把模型费用按 0 释放: cost=%s settled=%v in=%d out=%d", cost, settled, inTok, outTok)
		}
		period := billingPeriodStart(e.svc.d.Now().UTC()).Format("2006-01-02")
		userAcct := e.billingAccountID(t, "user", task.UserID, period)
		if got := e.billingScalar(t, `SELECT used::text FROM platform.billing_account WHERE id = $1`, userAcct); got != "0.000020" {
			t.Fatalf("模型费用应按实际扣账户: used=%s", got)
		}
	})
	t.Run("计费结算冲突写入待对账审计（审计 H2）", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-reclaim")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		var taskID uuid.UUID
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				// 模拟预扣行在模型调用期间被超时回收（settled=true + reclaimed）：结算应 conflict，不能静默按 0 结束。
				e.exec(t, `UPDATE platform.usage_record SET settled = true, cost = 0,
price_snapshot = price_snapshot || '{"reclaimed":true}'::jsonb WHERE task_id = $1`, taskID)
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		taskID = task.ID
		e.seedAgentBilling(t, task.UserID, "100000")
		q := &agentFakeAtomicQuota{limit: 100000}
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || !strings.Contains(res.Task.Error.Message, "结算模型费用失败") {
			t.Fatalf("结算冲突应 failed 且说明结算失败: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		// 待对账审计保留实际 usage（input=10/output=5、usageRecordId、taskId），供财务对账/重算。
		var n int
		var argsRaw []byte
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.billing.settle' AND outcome = 'error' AND args->>'taskId' = $1`, task.ID.String()).Scan(&n); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.billing.settle' AND outcome = 'error' AND args->>'taskId' = $1 LIMIT 1`, task.ID.String()).Scan(&argsRaw)
		})
		if n != 1 {
			t.Fatalf("应写 1 条待对账审计: %d", n)
		}
		var auditArgs map[string]any
		if err := json.Unmarshal(argsRaw, &auditArgs); err != nil {
			t.Fatalf("解析审计 args: %v", err)
		}
		if auditArgs["inputTokens"] != float64(10) || auditArgs["outputTokens"] != float64(5) {
			t.Fatalf("审计应保留实际 token 用量: %v", auditArgs)
		}
		// 计费结算失败时每日配额仍按实际结算（不能按 0 释放导致少计）。
		_, _, settles := q.snapshot()
		if settles != 1 {
			t.Fatalf("计费失败时配额应结算一次: settles=%d", settles)
		}
		q.mu.Lock()
		actual := q.settles[0].Actual
		q.mu.Unlock()
		if actual != int64(15) {
			t.Fatalf("配额结算实际用量应=15（10+5），实际 %d", actual)
		}
	})
	t.Run("Skill 任务 purpose=skill（含 skill_prompt 来源）", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-skill")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Source = []string{SourceConsoleInput, SourceSkillPrompt}
		})
		e.seedAgentBilling(t, task.UserID, "100000")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("RunTask: state=%v err=%v", res.Task.State, err)
		}
		var purpose string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT purpose FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&purpose)
		})
		if purpose != "skill" {
			t.Fatalf("含 skill_prompt 的任务 purpose 应为 skill，实际 %q", purpose)
		}
	})
	t.Run("BillingBinding 冻结设置透传到模型请求（M1）", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-bill-bind")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "100000")
		snapshot := struct{ Provider string }{Provider: "frozen-settings"}
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingBinding{model: modelID, binding: snapshot}})
		if res, err := e.svc.RunTask(context.Background(), task.ID); err != nil || res.Task.State != TaskDone {
			t.Fatalf("RunTask: state=%v err=%v", res.Task.State, err)
		}
		req := model.request(t, 0)
		if req.Model != modelID {
			t.Fatalf("模型 ID 应冻结: %q", req.Model)
		}
		if b, ok := req.Binding.(struct{ Provider string }); !ok || b.Provider != "frozen-settings" {
			t.Fatalf("BillingBinding 快照应透传到 AgentModelRequest.Binding: %+v", req.Binding)
		}
	})
}

// ADR-196/197：默认只计量（无账户也放行）；提供方未返回 usage 时按字节估算 token 并标记 estimated。
func TestAgentModelBillingEstimatedUsage(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingBillingEnforce)
	modelID := uniq("agent-est-model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			r := agentTextResponse("已经整理好了本周的客户回访清单")
			r.Usage = AgentUsage{}
			return r, nil
		},
	}}
	// 预算放宽：估算按整个请求字节计（含人设 / 记忆段与记忆工具，ADR-256～258），本用例验证的是只计量放行而非预算。
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxTokens":20000,"maxWrites":2}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("只计量模式无账户也应完成: state=%v err=%v taskErr=%+v", res.Task.State, err, res.Task.Error)
	}
	var inTok, outTok int64
	var estimated bool
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT input_tokens, output_tokens, estimated FROM platform.usage_record WHERE task_id = $1`, task.ID).Scan(&inTok, &outTok, &estimated)
	})
	if !estimated || inTok <= 0 || outTok <= 0 {
		t.Fatalf("应按字节估算并标记: in=%d out=%d estimated=%v", inTok, outTok, estimated)
	}
}
