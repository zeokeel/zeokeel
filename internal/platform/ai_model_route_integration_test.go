package platform

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// agentFakePurposeBinding 实现 AgentBillingBindingFor：记录运行时传入的用途（多模型按用途选用，ADR-279）。
type agentFakePurposeBinding struct {
	model    string
	purposes []string
}

func (b *agentFakePurposeBinding) BillingModel(context.Context) (string, error) { return b.model, nil }
func (b *agentFakePurposeBinding) BillingBinding(context.Context) (string, any, error) {
	return b.model, "binding", nil
}
func (b *agentFakePurposeBinding) BillingBindingFor(_ context.Context, purpose string) (string, any, error) {
	b.purposes = append(b.purposes, purpose)
	return b.model + "-" + purpose, "binding-" + purpose, nil
}

// 个人助理按用途解析模型（personal / routine），模型调用请求带用途；缓存读写 token 写入 usage_record 并计价（ADR-281）。
func TestAgentModelPurposeAndCacheTokens(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	base := uniq("agent-purpose-model")
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": base + "-personal", "inputPerMtok": 1, "outputPerMtok": 2,
		"cacheReadPerMtok": 0.1, "cacheWritePerMtok": 1.25})
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			r := agentTextResponse("完成")
			r.Usage = AgentUsage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 1000, CacheWriteTokens: 100}
			return r, nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.seedAgentBilling(t, task.UserID, "100000")
	fb := &agentFakePurposeBinding{model: base}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: fb})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("RunTask: state=%v err=%v taskErr=%+v", res.Task.State, err, res.Task.Error)
	}
	if len(fb.purposes) == 0 || fb.purposes[0] != "personal" {
		t.Fatalf("应按 personal 用途解析模型: %v", fb.purposes)
	}
	req := model.request(t, 0)
	if req.Model != base+"-personal" || req.Binding != "binding-personal" || req.Purpose != "personal" {
		t.Fatalf("模型请求应使用按用途冻结的配置: %+v", req)
	}
	var cacheRead, cacheWrite int64
	var cost string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT cache_read_tokens, cache_write_tokens, cost::text FROM platform.usage_record WHERE task_id = $1`, task.ID).
			Scan(&cacheRead, &cacheWrite, &cost)
	})
	// 10*1 + 5*2 + 1000*0.1 + 100*1.25 = 10 + 10 + 100 + 125 = 245 微元
	if cacheRead != 1000 || cacheWrite != 100 || cost != "0.000245" {
		t.Fatalf("缓存 token 计量/计价: read=%d write=%d cost=%s", cacheRead, cacheWrite, cost)
	}
}
