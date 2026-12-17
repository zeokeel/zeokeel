package platform

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 外部工具未授权：工具结果保留 "去授权" 直达地址与原因，助理据此在回答里给员工链接（第 12.11.5 节，ADR-236）。
func TestAgentToolErrorKeepsConnectLink(t *testing.T) {
	ce := contract.Errorf(contract.CodeForbidden, "尚未授权外部服务 \"Jira\"，或授权已失效")
	ce.Details = map[string]any{"connectUrl": "/me/connections?connect=abc", "serverTitle": "Jira"}
	var out struct {
		Error map[string]string `json:"error"`
	}
	if err := json.Unmarshal(agentToolErrorResult(ce, "工具调用失败"), &out); err != nil {
		t.Fatal(err)
	}
	if out.Error["connectUrl"] != "/me/connections?connect=abc" || !strings.Contains(out.Error["message"], "Jira") ||
		!strings.Contains(out.Error["hint"], "/me/connections?connect=abc") {
		t.Fatalf("应保留直达地址与原因：%v", out.Error)
	}
	if agentConnectURL(ce) != "/me/connections?connect=abc" {
		t.Fatal("agentConnectURL")
	}
	// 只接受站内 /me/connections 地址（外部错误文本不能注入任意链接）
	ce.Details["connectUrl"] = "https://evil.example/x"
	if agentConnectURL(ce) != "" {
		t.Fatal("不应接受站外地址")
	}
	// 普通 forbidden 不变
	plain := agentToolErrorResult(contract.Errorf(contract.CodeForbidden, "x"), "工具调用失败")
	if strings.Contains(string(plain), "connectUrl") || !strings.Contains(string(plain), "没有权限执行该操作") {
		t.Fatalf("%s", plain)
	}
}
