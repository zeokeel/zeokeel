package platform

import (
	"context"
	"strings"
	"testing"
	"time"
)

// fix5 N8（ADR-372）：员工停止任务后点"继续"，新任务的上下文里要带上被停止任务已经完成的步骤与已产出的文件，
// 并明确说明"以下步骤已完成，不要重做"——否则模型会从头再做一遍。
func TestAgentContinueCarriesStoppedProgress(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)

	out := e.mustPersonalChat(t, pa, map[string]any{"message": "分几步做：1) 统计孪生质数 2) 统计质数个数 3) 写成报告"})
	conv, t1 := out["conversationId"].(string), out["taskId"].(string)
	id1 := mustUUID(t, t1)
	// 已完成两步（第二步之后停止）；第三步开始了但没有结果；还有一步失败了
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolStarted, map[string]any{"callId": "c1", "capabilityId": "bash", "title": "执行命令",
		"command": "python3 twin.py", "description": "统计 1 到 100 万的孪生质数"})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolResult, map[string]any{"callId": "c1", "capabilityId": "bash", "ok": true, "stdout": "8169"})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolStarted, map[string]any{"callId": "c2", "capabilityId": "bash", "title": "执行命令",
		"command": "python3 bad.py", "description": "试一个写错的脚本"})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolResult, map[string]any{"callId": "c2", "capabilityId": "bash", "ok": false})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolStarted, map[string]any{"callId": "c3", "capabilityId": "write_file", "title": "写入文件"})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolResult, map[string]any{"callId": "c3", "capabilityId": "write_file", "ok": true,
		"file": map[string]any{"op": "write", "path": "outputs/质数统计.md", "created": true}})
	e.svc.agentEmitEvent(ctx, id1, TaskEventToolStarted, map[string]any{"callId": "c4", "capabilityId": "bash", "title": "执行命令",
		"command": "python3 report.py", "description": "生成最终报告"})
	if _, err := e.svc.CancelTask(ctx, id1, nil); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	out2 := e.mustPersonalChat(t, pa, map[string]any{"message": "继续刚才被停止的任务，从停下的地方接着做", "conversationId": conv})
	t2, err := e.svc.GetTask(ctx, mustUUID(t, out2["taskId"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	hist, err := e.svc.agentConversationHistory(ctx, t2, 20)
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, m := range hist {
		all.WriteString(string(m.Role) + ": " + agentHistoryText(m) + "\n")
	}
	text := all.String()
	for _, want := range []string{"以下步骤已完成，不要重做", "统计 1 到 100 万的孪生质数", "outputs/质数统计.md"} {
		if !strings.Contains(text, want) {
			t.Errorf("新任务的上下文缺少 %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{"试一个写错的脚本", "生成最终报告"} {
		if strings.Contains(text, bad) {
			t.Errorf("未完成或失败的步骤不应列为已完成 %q:\n%s", bad, text)
		}
	}
	// 历史末尾仍是本次"继续"的话（运行时据此判断不必再追加 goal）
	if last := hist[len(hist)-1]; last.Role != AgentRoleUser || !strings.Contains(agentHistoryText(last), "继续刚才被停止的任务") {
		t.Fatalf("历史末尾应是本次消息: %+v", last)
	}

	// 上一个任务是正常完成的：不加这段说明
	out3 := e.mustPersonalChat(t, pa, map[string]any{"message": "统计 1 到 100 的质数"})
	t3 := mustUUID(t, out3["taskId"].(string))
	e.exec(t, `UPDATE platform.agent_task SET state = 'done' WHERE id = $1`, t3)
	e.svc.appendAgentAssistantMessage(ctx, t3, "共 25 个。")
	out4 := e.mustPersonalChat(t, pa, map[string]any{"message": "再列出来", "conversationId": out3["conversationId"].(string)})
	t4, _ := e.svc.GetTask(ctx, mustUUID(t, out4["taskId"].(string)))
	hist4, _ := e.svc.agentConversationHistory(ctx, t4, 20)
	for _, m := range hist4 {
		if strings.Contains(agentHistoryText(m), "不要重做") {
			t.Fatalf("上一个任务已完成时不应加说明: %s", agentHistoryText(m))
		}
	}
}
