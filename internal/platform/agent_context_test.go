package platform

import (
	"strings"
	"testing"
)

// 第一层：清理旧工具结果（ADR-309）——保留最近 3 条工具结果消息与调用本身，较早的大结果换成占位。
func TestAgentClearOldToolResults(t *testing.T) {
	big := strings.Repeat("内容", 1000)
	msgs := []AgentMessage{limitsUser(limitsText("分析文件"))}
	for i := range 6 {
		id := "c" + string(rune('0'+i))
		msgs = append(msgs, limitsAsst(limitsUse(id, "bash", `{"command":"cat f"}`)))
		content := big
		if i == 1 {
			content = "短结果"
		}
		msgs = append(msgs, limitsUser(agentToolResultBlock(id, content, false)))
	}
	out, cleared := agentClearOldToolResults(msgs, 3, 1000)
	if cleared != 2 {
		t.Fatalf("应清理 2 条（第 0、2 条大结果；第 1 条短结果保留；最近 3 条保留），实际 %d", cleared)
	}
	if out[2].Content[0].Content != agentClearedToolResult || out[2].Content[0].ToolUseID != "c0" {
		t.Fatalf("第 0 条应被替换为占位并保留配对: %+v", out[2].Content[0])
	}
	if out[4].Content[0].Content != "短结果" {
		t.Fatal("短结果不应清理")
	}
	if out[12].Content[0].Content != big {
		t.Fatal("最近的工具结果不应清理")
	}
	if msgs[2].Content[0].Content != big {
		t.Fatal("不应修改入参")
	}
	// 再次清理无新增（幂等，前缀稳定）。
	if _, again := agentClearOldToolResults(out, 3, 1000); again != 0 {
		t.Fatalf("重复清理应无新增: %d", again)
	}
}

// 第二层：摘要压缩的切分点——保留部分从助理消息开始，且不拆开 tool_use / tool_result。
func TestAgentCompactSplit(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("目标"))}
	for i := range 8 {
		id := "c" + string(rune('0'+i))
		msgs = append(msgs, limitsAsst(limitsUse(id, "bash", `{}`)), limitsUser(agentToolResultBlock(id, strings.Repeat("x", 400), false)))
	}
	split := agentCompactSplit(msgs, 300)
	if split <= 1 || split >= len(msgs) {
		t.Fatalf("split = %d", split)
	}
	if msgs[split].Role != AgentRoleAssistant {
		t.Fatalf("保留部分应从助理消息开始: %s", msgs[split].Role)
	}
	// 太短无法压缩。
	if s := agentCompactSplit(msgs[:3], 10); s != 0 {
		t.Fatalf("消息太少不应压缩: %d", s)
	}
	compacted := agentCompactedMessages("目标", "已读完前半部分", msgs[split:])
	if compacted[0].Role != AgentRoleUser || !strings.Contains(compacted[0].Content[0].Text, "之前进展摘要") ||
		!strings.Contains(compacted[0].Content[0].Text, "目标") || compacted[1].Role != AgentRoleAssistant {
		t.Fatalf("压缩后消息 = %+v", compacted[:2])
	}
}
