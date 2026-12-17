package platform

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type agentFakeQuota struct {
	mu       sync.Mutex
	used     int64
	limit    int64
	added    int64
	checks   int
	checkErr error
}

func (q *agentFakeQuota) TokensToday(context.Context, time.Time) (int64, int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.checks++
	if q.checkErr != nil {
		return 0, q.limit, q.checkErr
	}
	return q.used, q.limit, nil
}

func (q *agentFakeQuota) AddTokens(_ context.Context, _ time.Time, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used += n
	q.added += n
	return nil
}

// 审计 H3：每日 token 上限在模型调用前拦截；成功调用后累加配额（与助手共享 quota_usage）。
func TestAgentRuntimeDailyTokenQuota(t *testing.T) {
	t.Run("达到上限时模型不被调用", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应被调用"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		quota := &agentFakeQuota{used: 100, limit: 100}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Quota: quota})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if model.callCount() != 0 {
			t.Fatalf("达到每日上限后不得调用模型：calls=%d", model.callCount())
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || !strings.Contains(res.Task.Error.Message, "今天助理的使用量已达到平台上限") {
			t.Fatalf("应 failed 且提示每日上限: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if quota.checks == 0 {
			t.Fatal("应检查配额")
		}
	})
	t.Run("成功调用后累加 token", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		quota := &agentFakeQuota{used: 10, limit: 1000}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv)
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Quota: quota})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if quota.added != 15 { // agentTextResponse: 10+5
			t.Fatalf("配额累加 = %d，want 15", quota.added)
		}
	})
}

// ADR-307：budget:{} 不设次数 / token / 写操作上限（只按余额限制）；防失控靠循环保护与墙钟（ADR-308）。
func TestAgentRuntimeDefaultBudgetLimits(t *testing.T) {
	t.Run("budget:{} 不限模型调用次数：30 步（参数各不相同）后完成", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 30)
		for i := range steps {
			args := fmt.Sprintf(`{"page":%d}`, i)
			steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 20000, OutputTokens: 100}, agentToolUseBlock(fmt.Sprintf("call-%d", i), "crm.customer.query", args)), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{}`)
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("默认不限次数与 token，应完成: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 31 || inv.callCount() != 30 {
			t.Fatalf("模型 %d 次 / 工具 %d 次，want 31 / 30", model.callCount(), inv.callCount())
		}
	})
	t.Run("budget:{} 同一工具相同参数连续 20 次：循环保护收尾并 blocked", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 40)
		for i := range steps {
			steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) == 0 {
					return agentTextResponse("已查过客户列表，但一直没有找到目标客户。"), nil
				}
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("call-%d", i), "crm.customer.query", `{}`)), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{}`)
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("循环应收尾并 blocked(budget_exhausted): state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if inv.callCount() != 20 || model.callCount() != 21 {
			t.Fatalf("工具 %d 次 / 模型 %d 次，want 20 / 21（第 21 次是收尾）", inv.callCount(), model.callCount())
		}
		if !strings.Contains(res.Task.Error.Message, "重复") {
			t.Fatalf("循环文案 = %q", res.Task.Error.Message)
		}
	})
	t.Run("budget:{} bash 之外的业务写操作也不限次数", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 15)
		for i := range steps {
			args := fmt.Sprintf(`{"id":"c%d"}`, i)
			steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("call-%d", i), "crm.customer.update", args)), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{}`)
			in.AllowedCaps = []string{"crm.customer.update"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || inv.callCount() != 15 {
			t.Fatalf("默认不限写操作: state=%s err=%+v 写 %d 次", res.Task.State, res.Task.Error, inv.callCount())
		}
	})
	t.Run("显式 maxModelCalls=100 不再收敛到 24", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 30)
		for i := range steps {
			args := fmt.Sprintf(`{"page":%d}`, i)
			steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("call-%d", i), "crm.customer.query", args)), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{"maxModelCalls":100}`)
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || model.callCount() != 31 {
			t.Fatalf("state=%s calls=%d", res.Task.State, model.callCount())
		}
	})
}

// 墙钟（ADR-307）：默认 120 分钟（agent.task.max_active_minutes），以首次运行为锚点、跨回合不重置；到点优雅收尾。
func TestAgentRuntimeDeadlineAnchoredToFirstRun(t *testing.T) {
	t.Run("默认 120 分钟跨回合生效：到点收尾 + blocked", func(t *testing.T) {
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				now = now.Add(20 * time.Minute) // 20 分钟：远低于默认 120 分钟
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("call-1", "crm.customer.query", `{"p":1}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				now = now.Add(110 * time.Minute) // 累计 130 分钟
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("call-2", "crm.customer.query", `{"p":2}`)), nil
			},
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) != 0 {
					t.Errorf("收尾调用不应带工具: %d", len(req.Tools))
				}
				return agentTextResponse("已查了两页客户，还差最后汇总。"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{}`)
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("墙钟到点应收尾 blocked(budget_exhausted): state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 3 || inv.callCount() != 2 {
			t.Fatalf("模型 %d / 工具 %d，want 3 / 2", model.callCount(), inv.callCount())
		}
	})
	t.Run("显式超过 2 小时按创建+2h 截断（到点收尾）", func(t *testing.T) {
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
		anchor := now
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				now = now.Add(2*time.Hour + 10*time.Minute)
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("call-1", "crm.customer.query", `{}`)), nil
			},
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) != 0 {
					t.Errorf("第二次应是收尾调用（不带工具）")
				}
				return agentTextResponse("阶段性结论"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.Budget = []byte(`{"deadlineAt":"` + anchor.Add(3*time.Hour).Format(time.RFC3339) + `"}`)
			in.AllowedCaps = []string{"crm.customer.query"}
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("显式 >2h 应按创建+2h 截断: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 2 {
			t.Fatalf("超时后只应有一次收尾调用: model calls=%d", model.callCount())
		}
	})
	t.Run("budget:{} 不限 token：单次 13 万 token 也正常完成", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: "长回答"}}, StopReason: "end_turn",
					Usage: AgentUsage{InputTokens: 100000, OutputTokens: 30000}}, nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Budget = []byte(`{}`)
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("不应再按 token 停止: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
	})
}
