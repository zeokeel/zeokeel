package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func samplePersonalTools(n int) []AgentPersonalMCPTool {
	sid := uuid.MustParse("0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a")
	out := make([]AgentPersonalMCPTool, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, AgentPersonalMCPTool{ServerID: sid, Connection: "工单系统", Name: fmt.Sprintf("mcp__jira__t%d", i),
			Tool: fmt.Sprintf("t%d", i), Title: fmt.Sprintf("工具%d", i), Description: "读取工单", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: i%2 == 0})
	}
	return out
}

// 个人 MCP 工具不多时直接下发，描述带连接名。
func TestBuildAgentPersonalMCPDirect(t *testing.T) {
	defs, prompt := buildAgentPersonalMCPTools(samplePersonalTools(3))
	if len(defs) != 3 || defs[0].Name != "mcp__jira__t0" || !strings.HasPrefix(defs[0].Description, "[工单系统]") {
		t.Fatalf("直接模式工具定义错误：%+v", defs)
	}
	if !strings.Contains(prompt, "外部") {
		t.Fatalf("系统提示应说明结果是外部内容：%s", prompt)
	}
	if defs, _ := buildAgentPersonalMCPTools(nil); len(defs) != 0 {
		t.Fatal("没有个人工具时不下发")
	}
}

// 超过 30 个时只下发目录工具，系统提示列出名称与说明。
func TestBuildAgentPersonalMCPCatalog(t *testing.T) {
	defs, prompt := buildAgentPersonalMCPTools(samplePersonalTools(31))
	if len(defs) != 2 || defs[0].Name != AgentToolMCPDescribe || defs[1].Name != AgentToolMCPCall {
		t.Fatalf("目录模式应只有两个目录工具：%v", agentToolNames(defs))
	}
	if !strings.Contains(prompt, "mcp__jira__t30") || !strings.Contains(prompt, "工具30") {
		t.Fatalf("系统提示应列出工具名与说明：%s", prompt)
	}
}

func TestResolveAgentPersonalMCPCall(t *testing.T) {
	tools := samplePersonalTools(2)
	tool, args, errMsg := resolveAgentPersonalMCPCall(agentToolCall{Name: "mcp__jira__t1", Input: json.RawMessage(`{"id":"A"}`)}, tools)
	if errMsg != "" || tool == nil || tool.Tool != "t1" || string(args) != `{"id":"A"}` {
		t.Fatalf("直接调用解析错误：%v %s %s", tool, args, errMsg)
	}
	tool, args, errMsg = resolveAgentPersonalMCPCall(agentToolCall{Name: AgentToolMCPCall, Input: json.RawMessage(`{"tool":"mcp__jira__t0","arguments":{"q":1}}`)}, tools)
	if errMsg != "" || tool.Tool != "t0" || string(args) != `{"q":1}` {
		t.Fatalf("目录调用解析错误：%v %s %s", tool, args, errMsg)
	}
	if _, _, errMsg = resolveAgentPersonalMCPCall(agentToolCall{Name: "mcp__jira__gone"}, tools); errMsg == "" {
		t.Fatal("不存在的工具应返回错误")
	}
	if !isAgentPersonalMCPTool("mcp__x__y") || !isAgentPersonalMCPTool(AgentToolMCPCall) || isAgentPersonalMCPTool("platform_app_list") {
		t.Fatal("isAgentPersonalMCPTool 判定错误")
	}
}

type fakeStdioRunning map[uuid.UUID]bool

func (f fakeStdioRunning) PersonalTools(context.Context, uuid.UUID, uuid.UUID) ([]AgentPersonalMCPTool, error) {
	return nil, nil
}

func (f fakeStdioRunning) CallPersonalTool(context.Context, uuid.UUID, string, string, uuid.UUID, string, json.RawMessage) (*AgentPersonalMCPResult, error) {
	return nil, nil
}

func (f fakeStdioRunning) StdioRunning(id uuid.UUID) bool { return f[id] }

// ADR-416：在电脑环境里运行的连接冷启动时，时间线先显示"正在启动「xx」…"；已在运行、查看说明、网络连接都不显示。
func TestAgentPersonalMCPColdStartTitle(t *testing.T) {
	up, down := uuid.New(), uuid.New()
	pm := fakeStdioRunning{up: true}
	cold := &AgentPersonalMCPTool{ServerID: down, Connection: "文件助手", Tool: "read", Stdio: true}
	if got, ok := agentPersonalMCPColdStart(pm, cold, "mcp__files__read"); !ok || got != "正在启动「文件助手」…" {
		t.Fatalf("冷启动标题：%q %v", got, ok)
	}
	if _, ok := agentPersonalMCPColdStart(pm, cold, AgentToolMCPDescribe); ok {
		t.Fatal("查看说明不启动进程")
	}
	warm := &AgentPersonalMCPTool{ServerID: up, Connection: "x", Stdio: true}
	if _, ok := agentPersonalMCPColdStart(pm, warm, "mcp__x__y"); ok {
		t.Fatal("已在运行不显示")
	}
	remote := &AgentPersonalMCPTool{ServerID: down, Connection: "x"}
	if _, ok := agentPersonalMCPColdStart(pm, remote, "mcp__x__y"); ok {
		t.Fatal("网络连接不显示")
	}
}
