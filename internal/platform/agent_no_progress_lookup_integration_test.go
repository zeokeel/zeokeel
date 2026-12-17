package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fix5 B3（ADR-371）：知识库和平台里都没有的问题，能力目录每次都返回非空列表——旧判定每轮都当成"有新信息"，
// 走查里用了 15 轮。现在检索类空转 3 轮就提示、6 轮收尾。
func TestAgentNoProgressLookupConvergence(t *testing.T) {
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	searchCaps := func(i int) *AgentModelResponse {
		// 每轮换一个 limit：调用不是原地重复，能力目录每次都返回非空的能力列表
		return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
			agentToolUseBlock(fmt.Sprintf("s%d", i), AgentToolSearchCaps, fmt.Sprintf(`{"query":"查询","limit":%d}`, i+1)))
	}
	setup := func(in *CreateTaskInput) {
		in.Goal = "公司年会抽奖规则是什么？"
		in.AllowedCaps = []string{"crm.customer.query"}
		in.Budget = json.RawMessage(`{}`)
	}
	t.Run("三轮后提示，模型直接说明没找到", func(t *testing.T) {
		e := newTestEnv(t)
		nudgedAt := -1
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 12)
		for i := range steps {
			steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if strings.Contains(agentLastUserText(req), "没有得到新的信息") {
					if nudgedAt < 0 {
						nudgedAt = i
					}
					return agentTextResponse("没有找到年会抽奖规则，已查过知识库、全局搜索和记忆。"), nil
				}
				return searchCaps(i), nil
			}
		}
		model := &agentFakeModel{steps: steps}
		task, _ := agentRuntimeSetup(t, e, tools, model, &agentFakeInvoker{}, setup)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || nudgedAt != agentNoProgressLookupNudgeRounds || model.callCount() != agentNoProgressLookupNudgeRounds+1 {
			t.Fatalf("state=%s 提示于第 %d 次调用 共 %d 次模型调用", res.Task.State, nudgedAt, model.callCount())
		}
	})
	t.Run("一直不停则六轮收尾暂停", func(t *testing.T) {
		e := newTestEnv(t)
		steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 20)
		for i := range steps {
			steps[i] = agentWrapUpAware(func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { return searchCaps(i), nil })
		}
		model := &agentFakeModel{steps: steps}
		task, _ := agentRuntimeSetup(t, e, tools, model, &agentFakeInvoker{}, setup)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		// 6 轮检索 + 1 次收尾调用
		if res.Task.State != TaskBlocked || model.callCount() != agentNoProgressLookupStopRounds+1 {
			t.Fatalf("state=%s 模型调用 %d 次", res.Task.State, model.callCount())
		}
		stops := agentEventsOfType(mustEvents(t, e, task.ID), "budget_stop")
		if len(stops) != 1 || !strings.Contains(string(stops[0].Payload), agentStopNoProgress) {
			t.Fatalf("budget_stop = %+v", stops)
		}
	})
}
