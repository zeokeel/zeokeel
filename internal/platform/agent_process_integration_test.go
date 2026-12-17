package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 工作日志（U7，ADR-367）：回答去 Markdown；被编辑重发 / 重新生成替换掉的回答从工作日志里去掉。

func TestAgentDailyLogPlainAndSuperseded(t *testing.T) {
	e, _, alice := personalChatTestEnv(t)
	ctx := context.Background()
	pa := principal(alice)
	readLog := func() string {
		t.Helper()
		var content string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(string_agg(content, E'\n' ORDER BY day), '') FROM platform.agent_memory WHERE user_id = $1 AND kind = 'daily'`, alice).Scan(&content)
		})
		return content
	}

	first := e.mustPersonalChat(t, pa, map[string]any{"message": "统计 1 到 100 的质数"})
	conv, t1 := first["conversationId"].(string), first["taskId"].(string)
	msgDone(t, e, t1)
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, t1), "## 结果\n\n| 项 | 值 |\n|---|---|\n| 个数 | 25 |\n\n**旧回答**")
	log := readLog()
	if !strings.Contains(log, "统计 1 到 100 的质数 → 结果") || strings.Contains(log, "**") || strings.Contains(log, "|") {
		t.Fatalf("工作日志应是去掉 Markdown 的文字: %q", log)
	}
	other := e.mustPersonalChat(t, pa, map[string]any{"message": "另一件事"})
	msgDone(t, e, other["taskId"].(string))
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, other["taskId"].(string)), "另一件事的回答")

	// 重新生成：旧回答从工作日志里去掉，别的对话的日志不受影响
	regen := e.mustPersonalChat(t, pa, map[string]any{"message": "统计 1 到 100 的质数", "conversationId": conv, "replaceFrom": t1})
	log = readLog()
	if strings.Contains(log, "旧回答") {
		t.Fatalf("被替换的回答不应留在工作日志里: %q", log)
	}
	if !strings.Contains(log, "另一件事的回答") {
		t.Fatalf("别的对话的日志应保留: %q", log)
	}
	msgDone(t, e, regen["taskId"].(string))
	e.svc.appendAgentAssistantMessage(ctx, mustUUID(t, regen["taskId"].(string)), "新回答")
	if log = readLog(); !strings.Contains(log, "新回答") || strings.Count(log, "统计 1 到 100 的质数") != 1 {
		t.Fatalf("新回答应记一行、旧的不再出现: %q", log)
	}
}
