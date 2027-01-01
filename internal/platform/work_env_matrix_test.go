package platform

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// 工作环境/需求组合场景矩阵（至少 100 种，第 20 章）：从 test/fixtures/scenarios/work-environments.json 读取场景，
// 逐条验证运行时提示、工具环境、上下文预算与循环/空转保护。构建助手的 30 条由 internal/assistant 的同名矩阵测试覆盖。
type workEnvScenario struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Requirement string `json:"requirement"`
	Assertion   string `json:"assertion"`
	Environment struct {
		Shell         bool   `json:"shell"`
		Catalog       bool   `json:"catalog"`
		File          string `json:"file"`
		Task          string `json:"task"`
		Pattern       string `json:"pattern"`
		Limit         int    `json:"limit"`
		ContextWindow int    `json:"contextWindow"`
		Command       string `json:"command"`
		ReadOnly      bool   `json:"readOnly"`
		McpTools      int    `json:"mcpTools"`
	} `json:"environment"`
	Expected struct {
		MaxTranscriptRunes int    `json:"maxTranscriptRunes"`
		ShellGuidance      bool   `json:"shellGuidance"`
		CatalogGuidance    bool   `json:"catalogGuidance"`
		StopKind           string `json:"stopKind"`
		NoProgressStop     bool   `json:"noProgressStop"`
		NoProgressNudge    bool   `json:"noProgressNudge"`
		ReadOnly           bool   `json:"readOnly"`
		McpMode            string `json:"mcpMode"`
		McpTools           int    `json:"mcpTools"`
		McpTruncated       int    `json:"mcpTruncated"`
	} `json:"expected"`
}

func loadWorkEnvMatrix(t *testing.T) []workEnvScenario {
	t.Helper()
	raw, err := os.ReadFile("../../test/fixtures/scenarios/work-environments.json")
	if err != nil {
		t.Fatalf("读取场景矩阵: %v", err)
	}
	var m struct {
		Count     int               `json:"count"`
		Scenarios []workEnvScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("解析场景矩阵: %v", err)
	}
	if len(m.Scenarios) < 100 || m.Count != len(m.Scenarios) {
		t.Fatalf("场景矩阵应至少 100 条且 count 一致：count=%d len=%d", m.Count, len(m.Scenarios))
	}
	seen := map[string]bool{}
	cats := map[string]int{}
	for _, s := range m.Scenarios {
		if s.ID == "" || seen[s.ID] || s.Requirement == "" || s.Assertion == "" {
			t.Fatalf("场景不完整或 ID 重复: %+v", s)
		}
		seen[s.ID] = true
		cats[s.Category]++
	}
	for _, cat := range []string{"assistant-office", "assistant-runtime", "loop-behavior", "assistant-safety", "assistant-mcp", "builder-prompt"} {
		if cats[cat] < 10 {
			t.Fatalf("场景类别 %s 太少: %d", cat, cats[cat])
		}
	}
	return m.Scenarios
}

func TestWorkEnvMatrix(t *testing.T) {
	all := loadWorkEnvMatrix(t)
	ran := 0
	for _, s := range all {
		if s.Category == "builder-prompt" {
			continue
		}
		s := s
		t.Run(s.ID+"/"+s.Category, func(t *testing.T) {
			switch s.Assertion {
			case "office_guidance":
				prompt := buildAgentSystemPrompt(&Task{Goal: s.Requirement}, &agentSkillRuntime{}, true, true)
				for _, want := range []string{"officecli/word", "load_skill", "present_files", "不要只反复查询", "完成前逐项对照", "update_plan"} {
					if !strings.Contains(prompt, want) {
						t.Fatalf("办公场景提示缺少 %q", want)
					}
				}
				if got := agentCompactTranscriptMaxRunes(int64(s.Environment.ContextWindow)); got != s.Expected.MaxTranscriptRunes {
					t.Fatalf("摘要转录上限: got %d want %d", got, s.Expected.MaxTranscriptRunes)
				}
			case "runtime_prompt":
				prompt := buildAgentSystemPrompt(&Task{Goal: s.Requirement}, &agentSkillRuntime{}, s.Environment.Shell, s.Environment.Catalog)
				if !strings.Contains(prompt, "update_plan") {
					t.Fatal("任务推进提示缺少 update_plan")
				}
				hasShell := strings.Contains(prompt, "officecli/word") && strings.Contains(prompt, "present_files")
				if hasShell != s.Expected.ShellGuidance {
					t.Fatalf("shell 指引: got %v want %v", hasShell, s.Expected.ShellGuidance)
				}
				hasCatalog := strings.Contains(prompt, "search_capabilities")
				if hasCatalog != s.Expected.CatalogGuidance {
					t.Fatalf("能力目录指引: got %v want %v", hasCatalog, s.Expected.CatalogGuidance)
				}
				if got := agentCompactTranscriptMaxRunes(int64(s.Environment.ContextWindow)); got != s.Expected.MaxTranscriptRunes {
					t.Fatalf("摘要转录上限: got %d want %d", got, s.Expected.MaxTranscriptRunes)
				}
			case "loop_behavior":
				msgs, loopLimit, errLimit := workEnvLoopMessages(s.Environment.Pattern, s.Environment.Limit)
				gotKind, _ := agentDetectLoop(msgs, loopLimit, errLimit)
				if gotKind != s.Expected.StopKind {
					t.Fatalf("循环保护: got %q want %q", gotKind, s.Expected.StopKind)
				}
				st := agentNoProgress(msgs)
				// 循环保护命中的 identical/error 场景由 agentDetectLoop 负责，这里只断言空转提示用例。
				if s.Environment.Pattern == "lookup_empty" || s.Environment.Pattern == "varied_progress" || s.Environment.Pattern == "mixed_tools" {
					if st.stop() != s.Expected.NoProgressStop || st.nudge() != s.Expected.NoProgressNudge {
						t.Fatalf("空转保护: stop=%v nudge=%v，want stop=%v nudge=%v", st.stop(), st.nudge(), s.Expected.NoProgressStop, s.Expected.NoProgressNudge)
					}
				}
			case "command_readonly":
				if got := agentCommandLocalReadOnly(s.Environment.Command); got != s.Expected.ReadOnly {
					t.Fatalf("命令 %q 本地只读判定: got %v want %v", s.Environment.Command, got, s.Expected.ReadOnly)
				}
			case "mcp_tools":
				tools := make([]AgentPersonalMCPTool, 0, s.Environment.McpTools)
				for i := 0; i < s.Environment.McpTools; i++ {
					tools = append(tools, AgentPersonalMCPTool{Connection: "测试连接", Name: fmt.Sprintf("mcp__srv__t%d", i),
						Tool: fmt.Sprintf("t%d", i), Title: fmt.Sprintf("工具%d", i), Description: "测试工具", InputSchema: []byte(`{"type":"object"}`)})
				}
				defs, prompt := buildAgentPersonalMCPTools(tools)
				if !strings.Contains(prompt, "【我的 MCP 连接】") {
					t.Fatal("缺少【我的 MCP 连接】提示段")
				}
				gotMode := "direct"
				if s.Environment.McpTools > agentPersonalMCPDirectLimit {
					gotMode = "catalog"
				}
				if gotMode != s.Expected.McpMode {
					t.Fatalf("MCP 暴露模式: got %s want %s", gotMode, s.Expected.McpMode)
				}
				if gotMode == "direct" {
					if len(defs) != s.Environment.McpTools {
						t.Fatalf("直接下发工具数: got %d want %d", len(defs), s.Environment.McpTools)
					}
				} else {
					if len(defs) != 2 || defs[0].Name != AgentToolMCPDescribe || defs[1].Name != AgentToolMCPCall {
						t.Fatalf("目录模式工具定义异常: %+v", defs)
					}
					if strings.Contains(prompt, "另有") != (s.Expected.McpTruncated > 0) {
						t.Fatalf("工具列表截断提示异常: truncated=%d prompt=%s", s.Expected.McpTruncated, prompt)
					}
					if s.Expected.McpTruncated > 0 && !strings.Contains(prompt, fmt.Sprintf("另有 %d 个工具未列出", s.Expected.McpTruncated)) {
						t.Fatalf("应列出未展示数量 %d", s.Expected.McpTruncated)
					}
				}
				// 解析：直接工具名与目录调用都应指向同一工具；不存在的工具应报错。
				callTool := tools[0].Name
				got, raw, errMsg := resolveAgentPersonalMCPCall(agentToolCall{Name: callTool, Input: json.RawMessage(`{}`)}, tools)
				if errMsg != "" || got == nil || got.Name != callTool || string(raw) != "{}" {
					t.Fatalf("直接解析失败: %v %s %q", got, raw, errMsg)
				}
				got, raw, errMsg = resolveAgentPersonalMCPCall(agentToolCall{Name: AgentToolMCPCall,
					Input: json.RawMessage(fmt.Sprintf(`{"tool":%q,"arguments":{"x":1}}`, callTool))}, tools)
				if errMsg != "" || got == nil || got.Name != callTool || !strings.Contains(string(raw), `"x":1`) {
					t.Fatalf("目录解析失败: %v %s %q", got, raw, errMsg)
				}
				if _, _, errMsg := resolveAgentPersonalMCPCall(agentToolCall{Name: "mcp__srv__missing", Input: json.RawMessage(`{}`)}, tools); errMsg == "" {
					t.Fatal("未知工具应返回错误说明")
				}
			default:
				t.Fatalf("未知断言 %q", s.Assertion)
			}
		})
		ran++
	}
	if ran != 120 {
		t.Fatalf("平台矩阵实际执行 %d 条，期望 120（另有 30 条构建矩阵，共 150）", ran)
	}
}

// workEnvLoopMessages 按场景构造带工具调用/结果的消息；loopLimit/errLimit 为管理员可设阈值。
func workEnvLoopMessages(pattern string, limit int) ([]AgentMessage, int, int) {
	msgs := []AgentMessage{limitsUser(limitsText("请查一下客户合同"))}
	rounds := limit
	switch pattern {
	case "identical_tool":
		rounds = 12
		for i := 0; i < rounds; i++ {
			id := fmt.Sprintf("c%d", i)
			msgs = append(msgs, limitsAsst(limitsUse(id, "crm.customer.query", `{"q":"张三"}`)),
				limitsUser(agentToolResultBlock(id, fmt.Sprintf("结果 %d", i), false)))
		}
		return msgs, limit, 5
	case "repeated_error":
		rounds = 8
		for i := 0; i < rounds; i++ {
			id := fmt.Sprintf("e%d", i)
			msgs = append(msgs, limitsAsst(limitsUse(id, "bash", fmt.Sprintf(`{"command":"curl x%d"}`, i))),
				limitsUser(agentToolResultBlock(id, "连接超时", true)))
		}
		return msgs, 20, limit
	case "varied_progress":
		for i := 0; i < rounds; i++ {
			id := fmt.Sprintf("v%d", i)
			msgs = append(msgs, limitsAsst(limitsUse(id, "crm.customer.query", fmt.Sprintf(`{"q":"客户%d"}`, i))),
				limitsUser(agentToolResultBlock(id, fmt.Sprintf("客户%d 的记录", i), false)))
		}
		return msgs, 20, 5
	case "lookup_empty":
		for i := 0; i < rounds; i++ {
			id := fmt.Sprintf("l%d", i)
			msgs = append(msgs, limitsAsst(limitsUse(id, "search_capabilities", fmt.Sprintf(`{"query":"合同%d"}`, i))),
				limitsUser(agentToolResultBlock(id, "[]", false)))
		}
		return msgs, 20, 5
	case "mixed_tools":
		for i := 0; i < 8; i++ {
			id := fmt.Sprintf("m%d", i)
			name, args, out := "crm.customer.query", fmt.Sprintf(`{"q":"客户%d"}`, i), fmt.Sprintf("客户%d 的记录", i)
			if i%2 == 1 {
				name, args, out = "search_capabilities", fmt.Sprintf(`{"query":"客户%d"}`, i), "[]"
			}
			msgs = append(msgs, limitsAsst(limitsUse(id, name, args)), limitsUser(agentToolResultBlock(id, out, false)))
		}
		return msgs, 20, 5
	default:
		return msgs, 20, 5
	}
}
