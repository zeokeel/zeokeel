package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// 处理过程与命令概括（ADR-367、368）：bash 的 description 参数、tool_started 带出，工作日志去 Markdown。

func TestAgentBashSchemaHasOptionalDescription(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Type        string `json:"type"`
			MaxLength   int    `json:"maxLength"`
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(agentBashSchema), &schema); err != nil {
		t.Fatalf("bash schema 不是合法 JSON: %v", err)
	}
	d, ok := schema.Properties["description"]
	if !ok || d.Type != "string" || d.MaxLength == 0 || d.MaxLength > 200 {
		t.Fatalf("bash 应有可选的 description 字符串参数（带长度上限）: %+v", schema.Properties)
	}
	if !strings.Contains(d.Description, "中文") {
		t.Fatalf("description 参数说明应要求一句中文概括: %q", d.Description)
	}
	for _, r := range schema.Required {
		if r == "description" {
			t.Fatal("description 应为可选参数（旧调用不受影响）")
		}
	}
	if !strings.Contains(agentBashToolDescription, "description") {
		t.Fatalf("bash 工具描述应要求模型填写 description: %s", agentBashToolDescription)
	}
}

func TestAgentBashToolDefUsesDescription(t *testing.T) {
	ix := buildAgentToolDefs(AgentToolset{}, nil, nil, true)
	for _, d := range ix.Defs {
		if d.Name == AgentToolBash {
			if d.Description != agentBashToolDescription {
				t.Fatalf("bash 工具定义应使用 agentBashToolDescription: %s", d.Description)
			}
			return
		}
	}
	t.Fatal("开启沙箱时应有 bash 工具")
}

func TestAgentStepStartDetailDescription(t *testing.T) {
	bash := agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`{"command":"python3 a.py","description":"  统计 1 到 100 的质数 \n"}`)}
	d := agentStepStartDetail(bash)
	if d["description"] != "统计 1 到 100 的质数" || d["command"] != "python3 a.py" {
		t.Fatalf("tool_started 应带出整理后的 description: %+v", d)
	}
	long := strings.Repeat("统", agentStepDescriptionMax+30)
	d = agentStepStartDetail(agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`{"command":"ls","description":"` + long + `"}`)})
	if utf8.RuneCountInString(d["description"].(string)) != agentStepDescriptionMax {
		t.Fatalf("description 应截断到 %d 字", agentStepDescriptionMax)
	}
	d = agentStepStartDetail(agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`{"command":"ls","description":"   "}`)})
	if _, ok := d["description"]; ok {
		t.Fatalf("空 description 不带出: %+v", d)
	}
}

func TestAgentDailyLogLinePlainText(t *testing.T) {
	summary := "## 水果对比\n\n| 名称 | 颜色 |\n|---|---|\n| 苹果 | 红色 |\n\n**结论：** 用 `python` 统计，详见 [报告](/assistant/files?path=a.md)。\n```python\nprint(1)\n```\n- 第一条\n> 引用"
	line := agentDailyLogLine("05:07", "## 统计 **质数**", summary)
	for _, bad := range []string{"##", "|", "**", "`", "](", "---", "```", "> "} {
		if strings.Contains(line, bad) {
			t.Fatalf("工作日志不应出现 Markdown 记号 %q: %s", bad, line)
		}
	}
	for _, want := range []string{"05:07 统计 质数 → ", "水果对比", "名称 颜色", "苹果 红色", "结论：", "python", "报告"} {
		if !strings.Contains(line, want) {
			t.Fatalf("工作日志应保留文字 %q: %s", want, line)
		}
	}
}

func TestAgentDailyLogDropLines(t *testing.T) {
	content := "05:07 统计质数 → 共 25 个\n05:13 统计质数 → 共 25 个（重新生成）\n06:00 别的事 → 好"
	got, changed := agentDailyLogDrop(content, []string{agentDailyLogLine("", "统计质数", "共 25 个")})
	if !changed || got != "05:13 统计质数 → 共 25 个（重新生成）\n06:00 别的事 → 好" {
		t.Fatalf("应只去掉被替换的那一行: changed=%v %q", changed, got)
	}
	got, changed = agentDailyLogDrop(content, []string{agentDailyLogLine("", "没有的事", "x")})
	if changed || got != content {
		t.Fatalf("没有匹配时不改: %q", got)
	}
	// 同一行只去掉一次（同样的问答做了两次、只替换了其中一次）
	dup := "05:07 a → b\n05:08 a → b"
	got, _ = agentDailyLogDrop(dup, []string{agentDailyLogLine("", "a", "b")})
	if got != "05:08 a → b" {
		t.Fatalf("同样的行只去掉最早的一行: %q", got)
	}
}
