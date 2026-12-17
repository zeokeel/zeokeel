package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计第十轮 H2：任务人工控制能力（resume/cancel）禁止 AI/自动化通道调用（acknowledgeEffects 必须由用户确认）；
// 人工通道（UI/用户令牌）可正常继续/取消。
func TestAgentTaskHumanControlChannels(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("完成"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{
		TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled, Message: "心跳超时"},
	}); err != nil {
		t.Fatalf("blocked: %v", err)
	}
	for _, ch := range []contract.Channel{contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow} {
		cp := principal(task.UserID)
		cp.Channel = ch
		for _, capID := range []string{"platform.agent.task.resume", "platform.agent.task.cancel"} {
			args := map[string]any{"taskId": task.ID.String()}
			if strings.HasSuffix(capID, ".resume") {
				args["acknowledgeEffects"] = true
			}
			_, err := e.invoke(t, cp, capID, args)
			if err == nil {
				t.Fatalf("%s 通道调用 %s 应 forbidden", ch, capID)
			}
			if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeForbidden {
				t.Fatalf("%s %s 应 forbidden，实际: %v", ch, capID, err)
			}
		}
	}
	// 人工通道：UI 可继续（blocked 无检查点 → queued 重头开始）。
	ui := principal(task.UserID)
	if _, err := e.invoke(t, ui, "platform.agent.task.resume", map[string]any{"taskId": task.ID.String(), "acknowledgeEffects": true}); err != nil {
		t.Fatalf("UI 通道 resume 应成功: %v", err)
	}
	cur, _ := e.svc.GetTask(context.Background(), task.ID)
	if cur.State != TaskQueued && cur.State != TaskRunning {
		t.Fatalf("resume 后应 queued/running: %s", cur.State)
	}
}
