package platform

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fix5 N5（ADR-372）：被停止（cancelled）的对话也生成自动标题——有员工消息，并且已经有回复或步骤时触发。
func TestAgentAutoTitleCancelled(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("孪生质数分步统计"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	titleOf := func(conv string) (string, string) {
		var title, src string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT title, title_source FROM platform.assistant_conversation WHERE id = $1`, mustUUID(t, conv)).Scan(&title, &src)
		})
		return title, src
	}

	// 停止前还没有任何回复或步骤：不生成（没有可概括的内容），也不改来源
	out0 := e.mustPersonalChat(t, pa, map[string]any{"message": "分几步做，统计 1 到 100 万的孪生质数"})
	conv0, task0 := out0["conversationId"].(string), out0["taskId"].(string)
	if _, err := e.svc.CancelTask(ctx, mustUUID(t, task0), nil); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	e.svc.agentAutoTitle(ctx, mustUUID(t, task0))
	if _, src := titleOf(conv0); src != "message" || model.callCount() != 0 {
		t.Fatalf("没有步骤时不应生成: src=%s calls=%d", src, model.callCount())
	}

	// 有步骤后被停止：生成标题（开启自动标题时，停止后自动触发）
	e.svc.SetAgentAutoTitle(true)
	out := e.mustPersonalChat(t, pa, map[string]any{"message": "分几步做，每一步单独执行一条命令：1) 统计 1 到 100 万的孪生质数"})
	conv, task := out["conversationId"].(string), out["taskId"].(string)
	e.svc.agentEmitEvent(ctx, mustUUID(t, task), TaskEventToolStarted, map[string]any{"callId": "c1", "capabilityId": "bash", "title": "执行命令", "description": "统计孪生质数"})
	if _, err := e.svc.CancelTask(ctx, mustUUID(t, task), nil); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		title, src := titleOf(conv)
		if src == "auto" {
			if title != "孪生质数分步统计" {
				t.Fatalf("自动标题 = %q", title)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("被停止的对话没有生成标题: %q/%q", title, src)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if req := model.request(t, 0); req.Purpose != "light" {
		t.Fatalf("应使用 light 用途: %q", req.Purpose)
	}
}
