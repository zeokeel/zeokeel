package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 回归（试用反馈 "我分析了一个文件，提示我：没有完成。任务预算已用尽"）：员工上传 53KB 文件让助理分析，
// 助理用 bash 分 10 段读文件（每段约 16KB 输出）、再查一次数据后回答——默认设置（budget:{}）下必须完成。
func TestAgentRegression53KBFileAnalysis(t *testing.T) {
	e, cat, user := personalChatTestEnv(t)
	p := principal(user)
	chunk := strings.Repeat("key: value # 配置项说明\n", 16*1024/len("key: value # 配置项说明\n"))
	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: chunk}}
	steps := []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){}
	input := int64(3000)
	for i := range 10 {
		cmd := fmt.Sprintf(`{"command":"sed -n '%d,%dp' uploads/config.yaml"}`, i*120+1, (i+1)*120)
		in := input
		steps = append(steps, func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: in, OutputTokens: 120}, agentToolUseBlock(fmt.Sprintf("b%d", i), "bash", cmd)), nil
		})
		input += 4500 // 每次调用都重发全部上下文：累计输入远超旧的 120000 上限
	}
	steps = append(steps,
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: input, OutputTokens: 80}, agentToolUseBlock("q1", "crm.customer.query", `{}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: "这份配置共 3 个服务，问题在第 2 个服务的超时设置。"}},
				StopReason: "end_turn", Usage: AgentUsage{InputTokens: input + 500, OutputTokens: 400}}, nil
		},
	)
	model := &agentFakeModel{steps: steps}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	out := e.mustPersonalChat(t, p, map[string]any{"message": "我上传了 config.yaml（53 KB），帮我分析一下有什么问题"})
	taskID := uuid.MustParse(out["taskId"].(string))
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: taskID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatalf("领取任务: %v", err)
	}
	res, err := e.svc.RunTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("默认设置下应完成: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	if sh.callCount() != 10 || model.callCount() != 12 {
		t.Fatalf("bash %d 次 / 模型 %d 次，want 10 / 12", sh.callCount(), model.callCount())
	}
	used := parseAgentUsedCounters(res.Task.Used)
	if used.InputTokens <= 120000 || used.Writes != 0 {
		t.Fatalf("应超过旧的 token 上限且 bash 不计写操作: %+v", used)
	}
}

// 升级前创建的任务带旧的个人助理默认预算：按 "未设置" 处理（ADR-310）。
func TestAgentLegacyPersonalBudgetIgnored(t *testing.T) {
	e := newTestEnv(t)
	steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 14)
	for i := range steps {
		args := fmt.Sprintf(`{"p":%d}`, i)
		steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 20000, OutputTokens: 10}, agentToolUseBlock(fmt.Sprintf("c%d", i), "crm.customer.query", args)), nil
		}
	}
	model := &agentFakeModel{steps: steps}
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.query"}
		in.Budget = json.RawMessage(`{"maxModelCalls":12,"maxTokens":120000,"maxWrites":10}`)
	})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || model.callCount() != 15 {
		t.Fatalf("旧默认预算应视为未设置: state=%s err=%+v calls=%d", res.Task.State, res.Task.Error, model.callCount())
	}
}

// 循环保护（ADR-308）：同一错误连续 5 次 → 收尾 + blocked；重复次数可由管理员设置。
func TestAgentLoopProtection(t *testing.T) {
	t.Run("同一错误连续 5 次", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 10)
		for i := range steps {
			args := fmt.Sprintf(`{"id":"c%d"}`, i)
			steps[i] = agentWrapUpAware(func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("c%d", i), "crm.customer.update", args)), nil
			})
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
			return nil, contract.Errorf(contract.CodeForbidden, "没有权限修改客户")
		}}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.update"}
			in.Budget = json.RawMessage(`{}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("同一错误重复应收尾 blocked: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if inv.callCount() != 5 || model.callCount() != 6 {
			t.Fatalf("工具 %d / 模型 %d，want 5 / 6", inv.callCount(), model.callCount())
		}
		stops := agentEventsOfType(mustEvents(t, e, task.ID), "budget_stop")
		if len(stops) != 1 || !strings.Contains(string(stops[0].Payload), agentStopErrorLoop) {
			t.Fatalf("budget_stop = %+v", stops)
		}
	})
	t.Run("管理员把重复次数设为 3", func(t *testing.T) {
		e := newTestEnv(t)
		e.billingSetSetting(t, SettingAgentTaskLoopRepeat, "3")
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 10)
		for i := range steps {
			steps[i] = agentWrapUpAware(func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("c%d", i), "crm.customer.query", `{"q":"张三"}`)), nil
			})
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || inv.callCount() != 3 {
			t.Fatalf("state=%s 工具 %d 次", res.Task.State, inv.callCount())
		}
	})
}

// 上下文两层管理（ADR-309）。
func TestAgentContextManagement(t *testing.T) {
	bigOut := strings.Repeat("0123456789", 600) // 6000 字节 ≈ 1500 token
	t.Run("第一层：清理旧工具结果，不调用模型", func(t *testing.T) {
		e := newTestEnv(t)
		// 24k：系统提示与工具定义较完整时清理后仍低于 70%，确保本子用例覆盖的是第一层而不是第二层摘要。
		e.billingSetSetting(t, SettingAssistantContextWindow, "24000")
		sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: bigOut}}
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 8)
		for i := range steps {
			cmd := fmt.Sprintf(`{"command":"cat part%d"}`, i)
			steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("b%d", i), "bash", cmd)), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Budget = json.RawMessage(`{}`)
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || model.callCount() != 9 {
			t.Fatalf("state=%s err=%+v calls=%d", res.Task.State, res.Task.Error, model.callCount())
		}
		last := model.request(t, 8)
		if !strings.Contains(agentRequestText(last), agentClearedToolResult) {
			t.Fatal("最后一次请求应包含已清理的旧工具结果占位")
		}
		if n := strings.Count(agentRequestText(last), bigOut); n < 3 {
			t.Fatalf("最近 3 条工具结果应保留，实际 %d", n)
		}
		if est := agentEstimatePromptTokens(last.System, last.Messages, last.Tools); est > 24000*7/10 {
			t.Fatalf("清理后应低于阈值: %d", est)
		}
		for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), "context_compacted") {
			if strings.Contains(string(ev.Payload), `"compact"`) {
				t.Fatal("第一层足够时不应摘要压缩")
			}
		}
	})
	t.Run("第二层：仍接近窗口时摘要压缩（计量）", func(t *testing.T) {
		e := newTestEnv(t)
		e.billingSetSetting(t, SettingAssistantContextWindow, "8000")
		huge := strings.Repeat("abcdefghij", 900) // 9000 字节 ≈ 2250 token
		sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: huge}}
		var compactCalls int
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 12)
		for i := range steps {
			steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) == 0 && strings.Contains(req.System, "摘要") {
					compactCalls++
					return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: "已读完前几段，发现 2 个问题。"}},
						StopReason: "end_turn", Usage: AgentUsage{InputTokens: 50, OutputTokens: 20}}, nil
				}
				if i >= 6 {
					return agentTextResponse("分析完成"), nil
				}
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("b%d", i), "bash", fmt.Sprintf(`{"command":"cat p%d"}`, i))), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Budget = json.RawMessage(`{}`)
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if compactCalls == 0 {
			t.Fatal("应至少做一次摘要压缩")
		}
		if len(agentEventsOfType(mustEvents(t, e, task.ID), "context_compacted")) == 0 {
			t.Fatal("应写 context_compacted 事件")
		}
		found := false
		for i := range model.callCount() {
			r := model.request(t, i)
			if len(r.Tools) > 0 && len(r.Messages) > 0 && strings.Contains(agentMessageText(r.Messages[0]), "之前进展摘要") {
				found = true
			}
		}
		if !found {
			t.Fatal("压缩后的请求应以【之前进展摘要】开头")
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.InputTokens < 50 {
			t.Fatalf("摘要调用应计量: %+v", used)
		}
	})
}

func agentMessageText(m AgentMessage) string {
	var b strings.Builder
	for _, c := range m.Content {
		b.WriteString(c.Text)
		b.WriteString(c.Content)
	}
	return b.String()
}

func agentRequestText(r AgentModelRequest) string {
	var b strings.Builder
	for _, m := range r.Messages {
		b.WriteString(agentMessageText(m))
	}
	return b.String()
}

// 单个任务最高花费（ADR-307）与余额不足时的收尾（ADR-308）。
func TestAgentTaskCostLimits(t *testing.T) {
	t.Run("单个任务最高花费：到达后收尾 blocked", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-cost-cap")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2, "currency": "CNY"})
		e.billingSetSetting(t, SettingAgentTaskMaxCost, "0.00003")
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("c1", "crm.customer.query", `{"p":1}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("c2", "crm.customer.query", `{"p":2}`)), nil
			},
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) != 0 {
					t.Errorf("第 3 次应为收尾调用")
				}
				return agentTextResponse("查了两页客户。"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{}`)
		})
		e.seedAgentBilling(t, task.UserID, "100000")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("到达单任务最高花费应收尾 blocked: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 3 {
			t.Fatalf("模型调用 = %d", model.callCount())
		}
		stops := agentEventsOfType(mustEvents(t, e, task.ID), "budget_stop")
		if len(stops) != 1 || !strings.Contains(string(stops[0].Payload), agentStopCost) {
			t.Fatalf("budget_stop = %+v", stops)
		}
	})
	t.Run("余额不足：小额收尾调用仍可完成时给出阶段性结论", func(t *testing.T) {
		e := newTestEnv(t)
		modelID := uniq("agent-low-bal")
		e.billingSetSetting(t, SettingBillingEnforce, "true")
		e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": modelID, "inputPerMtok": 1, "outputPerMtok": 2})
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) != 0 {
					t.Errorf("余额不足时只应做收尾调用")
				}
				return agentTextResponse("还没开始处理，余额不足。"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.seedAgentBilling(t, task.UserID, "0.012")
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Billing: &agentFakeBillingModel{model: modelID}})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || !strings.Contains(res.Task.Error.Message, "余额") {
			t.Fatalf("余额不足应 blocked 并说明: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 1 {
			t.Fatalf("应做一次收尾调用: %d", model.callCount())
		}
	})
}

// 查不到就尽快收敛（ADR-365）：连续几轮没有新信息时提示模型直接说明；仍不停则收尾暂停（no_progress），不按调用次数。
func TestAgentNoProgressConvergence(t *testing.T) {
	empty := func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"items": []any{}}}, nil
	}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	t.Run("提示后模型直接说明没找到", func(t *testing.T) {
		e := newTestEnv(t)
		var nudgedAt int
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 12)
		for i := range steps {
			steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if strings.Contains(agentLastUserText(req), "没有得到新的信息") {
					if nudgedAt == 0 {
						nudgedAt = i
					}
					return agentTextResponse("没有找到差旅标准，已查过客户资料。"), nil
				}
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
					agentToolUseBlock(fmt.Sprintf("c%d", i), "crm.customer.query", fmt.Sprintf(`{"q":"差旅%d"}`, i))), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{fn: empty}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || nudgedAt != agentNoProgressNudgeRounds || inv.callCount() != agentNoProgressNudgeRounds {
			t.Fatalf("state=%s 提示于第 %d 次调用 工具 %d 次", res.Task.State, nudgedAt, inv.callCount())
		}
	})
	t.Run("一直不停则收尾暂停", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 20)
		for i := range steps {
			steps[i] = agentWrapUpAware(func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
					agentToolUseBlock(fmt.Sprintf("c%d", i), "crm.customer.query", fmt.Sprintf(`{"q":"差旅%d"}`, i))), nil
			})
		}
		model := &agentFakeModel{steps: steps}
		inv := &agentFakeInvoker{fn: empty}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || inv.callCount() != agentNoProgressStopRounds {
			t.Fatalf("state=%s 工具 %d 次", res.Task.State, inv.callCount())
		}
		stops := agentEventsOfType(mustEvents(t, e, task.ID), "budget_stop")
		if len(stops) != 1 || !strings.Contains(string(stops[0].Payload), agentStopNoProgress) {
			t.Fatalf("budget_stop = %+v", stops)
		}
		if last := model.request(t, model.callCount()-1); !strings.Contains(agentLastUserText(last), "没有查到新的信息") {
			t.Fatalf("收尾提示应说明没查到: %q", agentLastUserText(last))
		}
	})
}
