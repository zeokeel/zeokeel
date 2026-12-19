package platform

import (
	"strings"
	"testing"
)

// 员工在浏览器中叫停（第 21.10.5 节，ADR-475）：脚本、打开网页与结构化动作都给助理同一条明确说明：不要重试，结束本次回答。
func TestAgentBrowserUserStoppedMessage(t *testing.T) {
	err := &BrowserActionError{Code: "user_stopped", Message: "员工已在浏览器中叫停了助理的操作"}
	for _, name := range []string{AgentToolBrowserRun, AgentToolBrowserOpen} {
		code, msg := agentBrowserActionMessage(err)
		if code != "user_stopped" || !strings.Contains(msg, "停止") || !strings.Contains(msg, "不要") {
			t.Fatalf("%s: %s %s", name, code, msg)
		}
	}
	code, msg := agentBrowserPageErr(AgentToolBrowserClick, err)
	if code != "user_stopped" || !strings.Contains(msg, "结束本次回答") {
		t.Fatalf("页面动作: %s %s", code, msg)
	}
}
