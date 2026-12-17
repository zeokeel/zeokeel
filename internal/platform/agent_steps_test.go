package platform

import (
	"encoding/json"
	"strings"
	"testing"
)

// 步骤时间线与计划清单（ADR-327～329）单元测试。

func planCall(input string) agentToolCall {
	return agentToolCall{ID: "call-plan", Name: AgentToolUpdatePlan, Input: json.RawMessage(input)}
}

func TestAgentPlanToolReplacesWholeList(t *testing.T) {
	out := runAgentPlanTool(planCall(`{"items":[{"title":" 查询本周订单 ","status":"done"},{"title":"汇总金额","status":"in_progress"},{"title":"生成报表","status":"pending"}]}`))
	if out.IsError {
		t.Fatalf("合法计划不应报错: %s", out.Raw)
	}
	var res map[string]any
	_ = json.Unmarshal(out.Raw, &res)
	if res["ok"] != true || res["done"] != float64(1) || res["total"] != float64(3) {
		t.Fatalf("给模型的结果应为 {ok, done, total}: %s", out.Raw)
	}
	plan, _ := out.Extra["plan"].(map[string]any)
	items, _ := plan["items"].([]agentPlanItem)
	if len(items) != 3 || items[0].Title != "查询本周订单" || items[1].Status != "in_progress" {
		t.Fatalf("事件里的计划应为整理后的整张清单: %+v", out.Extra)
	}
}

func TestAgentPlanToolNormalizes(t *testing.T) {
	long := strings.Repeat("长", 200)
	out := runAgentPlanTool(planCall(`{"items":[{"title":"a","status":"in_progress"},{"title":"b","status":"in_progress"},{"title":"` + long + `","status":"pending"}]}`))
	if out.IsError {
		t.Fatalf("不应报错: %s", out.Raw)
	}
	items := out.Extra["plan"].(map[string]any)["items"].([]agentPlanItem)
	if items[0].Status != "in_progress" || items[1].Status != "pending" {
		t.Fatalf("同时只保留第一项为进行中: %+v", items)
	}
	if n := len([]rune(items[2].Title)); n != agentPlanTitleMax {
		t.Fatalf("标题应截断到 %d 字，得到 %d", agentPlanTitleMax, n)
	}
	// 空清单：撤掉计划
	empty := runAgentPlanTool(planCall(`{"items":[]}`))
	if empty.IsError || len(empty.Extra["plan"].(map[string]any)["items"].([]agentPlanItem)) != 0 {
		t.Fatalf("空清单应合法并撤掉计划: %s %+v", empty.Raw, empty.Extra)
	}
}

func TestAgentPlanToolRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"状态不认识":   `{"items":[{"title":"a","status":"doing"}]}`,
		"标题为空":    `{"items":[{"title":"  ","status":"pending"}]}`,
		"缺 items": `{}`,
		"不是 JSON": `{"items":`,
	}
	for name, in := range cases {
		out := runAgentPlanTool(planCall(in))
		if !out.IsError || out.Extra["plan"] != nil {
			t.Fatalf("%s：应报错且不下发计划: %s %+v", name, out.Raw, out.Extra)
		}
	}
	var many []string
	for i := 0; i < agentPlanMaxItems+1; i++ {
		many = append(many, `{"title":"x","status":"pending"}`)
	}
	if out := runAgentPlanTool(planCall(`{"items":[` + strings.Join(many, ",") + `]}`)); !out.IsError {
		t.Fatal("超过上限应报错")
	}
	bad := agentToolCall{ID: "c", Name: AgentToolUpdatePlan, InputError: "参数不是合法 JSON", Input: json.RawMessage(`{}`)}
	if out := runAgentPlanTool(bad); !out.IsError {
		t.Fatal("参数解析失败应报错")
	}
}

func TestAgentPlanIsMetaToolWithDefAndPrompt(t *testing.T) {
	if !isAgentMetaTool(AgentToolUpdatePlan) {
		t.Fatal("update_plan 应为元工具（不是能力）")
	}
	def := agentPlanToolDef()
	if def.Name != AgentToolUpdatePlan || !json.Valid(def.InputSchema) || def.Title == "" {
		t.Fatalf("工具定义异常: %+v", def)
	}
	if !strings.Contains(agentPlanPrompt, "update_plan") || !strings.Contains(agentPlanPrompt, "简单") {
		t.Fatalf("系统提示应说明何时列计划、简单问答不列: %s", agentPlanPrompt)
	}
}

func TestAgentStepStartDetail(t *testing.T) {
	bash := agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`{"command":"free -m\nuptime"}`)}
	if d := agentStepStartDetail(bash); d["command"] != "free -m\nuptime" {
		t.Fatalf("bash 应带命令: %+v", d)
	}
	longCmd := strings.Repeat("x", agentStepCommandMax+50)
	d := agentStepStartDetail(agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`{"command":"` + longCmd + `"}`)})
	if len([]rune(d["command"].(string))) != agentStepCommandMax {
		t.Fatalf("命令应截断到 %d 字", agentStepCommandMax)
	}
	search := agentToolCall{Name: AgentToolSearchCaps, Input: json.RawMessage(`{"query":" 客户 查询 "}`)}
	if d := agentStepStartDetail(search); d["query"] != "客户 查询" {
		t.Fatalf("查找操作应带关键词: %+v", d)
	}
	if d := agentStepStartDetail(agentToolCall{Name: "crm.customer.query", Input: json.RawMessage(`{}`)}); len(d) != 0 {
		t.Fatalf("能力调用不额外带参数: %+v", d)
	}
	if d := agentStepStartDetail(agentToolCall{Name: AgentToolBash, Input: json.RawMessage(`not json`)}); len(d) != 0 {
		t.Fatalf("参数不合法时不带细节: %+v", d)
	}
}

func TestAgentBashOutputDetail(t *testing.T) {
	d := agentBashOutputDetail(&AgentShellResult{ExitCode: 1, Stdout: "ok\n", Stderr: "warn\n", DurationMS: 1200, TimedOut: false})
	o := d["output"].(map[string]any)
	if o["stdout"] != "ok\n" || o["stderr"] != "warn\n" || o["exitCode"] != 1 || o["durationMs"] != int64(1200) || o["truncated"] != nil {
		t.Fatalf("输出摘要异常: %+v", o)
	}
	var lines []string
	for i := 0; i < 2000; i++ {
		lines = append(lines, "第"+strings.Repeat("行", 3))
	}
	big := strings.Join(lines, "\n")
	d = agentBashOutputDetail(&AgentShellResult{Stdout: big, Stderr: big, FullOutput: "/workspace/outputs/a.txt"})
	o = d["output"].(map[string]any)
	if len(o["stdout"].(string)) > agentStepStdoutMax || len(o["stderr"].(string)) > agentStepStderrMax {
		t.Fatalf("输出应截断: stdout=%d stderr=%d", len(o["stdout"].(string)), len(o["stderr"].(string)))
	}
	if o["truncated"] != true || o["fullOutput"] != "/workspace/outputs/a.txt" {
		t.Fatalf("截断应标记并带完整输出路径: %+v", o)
	}
	if s := o["stdout"].(string); !strings.HasPrefix(s, "第行行行") || strings.HasSuffix(s, "第行") {
		t.Fatalf("应按行截断（不留半行）: %q", s[len(s)-20:])
	}
	if d := agentBashOutputDetail(nil); d != nil {
		t.Fatal("没有结果时不带细节")
	}
}
