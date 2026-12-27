package platform

import (
	"encoding/json"
	"strings"
)

// 步骤时间线与计划清单（第 21.3.4.3、21.3.4.4 节，ADR-327～329）：
//   - 元工具 update_plan：整表替换的计划清单（pending / in_progress / done），结果给模型 {ok, done, total}，tool_result.plan 给界面；
//   - 步骤事件的业务细节：bash 的命令（tool_started.command）与输出摘要（tool_result.output），search_capabilities 的关键词。
// 计划只存在于任务事件中，不新增表结构（迁移 0040 为占位）。

const (
	AgentToolUpdatePlan = "update_plan"

	agentPlanMaxItems = 20
	agentPlanTitleMax = 120

	// agentStepCommandMax / agentStepQueryMax：tool_started 里命令与关键词的长度上限（字）。
	agentStepCommandMax = 2000
	agentStepQueryMax   = 200
	// agentStepStdoutMax / agentStepStderrMax：tool_result.output 中输出摘要的字节上限（按整行截断）。
	agentStepStdoutMax = 4096
	agentStepStderrMax = 2048
)

const agentPlanSchema = `{"type":"object","properties":{"items":{"type":"array","maxItems":20,"description":"完整的计划清单（每次提交整张清单，会替换上一次的）","items":{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":120,"description":"一句业务话，如「查询本周新增订单」"},"status":{"type":"string","enum":["pending","in_progress","done"]}},"required":["title","status"],"additionalProperties":false}}},"required":["items"],"additionalProperties":false}`

// agentPlanPrompt 是系统提示中关于计划清单的说明（复杂任务先列计划，简单问答不列）。
const agentPlanPrompt = "- 需要 3 步及以上或耗时较长的任务，先用 update_plan 列出计划（每项一句业务话），开始某项时把它标为 in_progress，做完立即标为 done；每次提交整张清单，同一时间只有一项 in_progress。结束任务（调用 finish 或给出最终答复）前，先把已做完的项标为 done。简单问答、一两步就能完成的事不要列计划。\n"

// agentPlanItem 是计划中的一项（事件 tool_result.plan.items）。
type agentPlanItem struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

// agentPlanToolDef 是 update_plan 的工具定义（个人助理与 Agent 平台任务都下发）。
func agentPlanToolDef() AgentToolDef {
	return AgentToolDef{
		Name:        AgentToolUpdatePlan,
		Title:       "更新计划",
		Description: "列出或更新本任务的计划清单，员工会在对话里看到进度。每次提交完整清单（替换上一次的）；状态 pending=待办、in_progress=进行中、done=已完成。",
		InputSchema: json.RawMessage(agentPlanSchema),
	}
}

// agentPlanOutcome 是一次 update_plan 调用的结果。
type agentPlanOutcome struct {
	Raw     json.RawMessage
	IsError bool
	Extra   map[string]any
}

func agentPlanError(msg string) agentPlanOutcome {
	raw, _ := json.Marshal(map[string]any{"ok": false, "error": msg})
	return agentPlanOutcome{Raw: raw, IsError: true, Extra: map[string]any{"error": true}}
}

// runAgentPlanTool 校验并整理计划（去空白、截断标题、最多一项进行中），返回给模型的结果与事件附加字段。
func runAgentPlanTool(call agentToolCall) agentPlanOutcome {
	if call.InputError != "" {
		return agentPlanError("参数不合法：" + call.InputError)
	}
	var in struct {
		Items *[]agentPlanItem `json:"items"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil || in.Items == nil {
		return agentPlanError("items 必填：完整的计划清单")
	}
	if len(*in.Items) > agentPlanMaxItems {
		return agentPlanError("计划最多 20 项，请合并相近的步骤")
	}
	items := make([]agentPlanItem, 0, len(*in.Items))
	running, done := false, 0
	for _, it := range *in.Items {
		title := truncateAgentRunes(strings.TrimSpace(it.Title), agentPlanTitleMax)
		if title == "" {
			return agentPlanError("每项计划都要有标题")
		}
		switch it.Status {
		case "pending", "done":
		case "in_progress":
			if running {
				it.Status = "pending" // 同一时间只保留第一项为进行中
			}
			running = true
		default:
			return agentPlanError("status 只能是 pending、in_progress 或 done")
		}
		if it.Status == "done" {
			done++
		}
		items = append(items, agentPlanItem{Title: title, Status: it.Status})
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "done": done, "total": len(items)})
	return agentPlanOutcome{Raw: raw, Extra: map[string]any{"plan": map[string]any{"items": items}}}
}

// agentStepStartDetail 返回 tool_started 事件的业务细节：bash 的命令、search_capabilities 的关键词；其余为空。
func agentStepStartDetail(call agentToolCall) map[string]any {
	out := map[string]any{}
	if call.InputError != "" {
		return out
	}
	switch call.Name {
	case AgentToolBash:
		var in struct {
			Command     string `json:"command"`
			Description string `json:"description"`
		}
		if json.Unmarshal(call.Input, &in) == nil && strings.TrimSpace(in.Command) != "" {
			out["command"] = truncateAgentRunes(in.Command, agentStepCommandMax)
			// 模型对命令的一句话概括（ADR-368）：作为员工看到的步骤标题
			if d := strings.Join(strings.Fields(in.Description), " "); d != "" {
				out["description"] = truncateAgentRunes(d, agentStepDescriptionMax)
			}
		}
	case AgentToolSearchCaps:
		var in struct {
			Query string `json:"query"`
		}
		if json.Unmarshal(call.Input, &in) == nil && strings.TrimSpace(in.Query) != "" {
			out["query"] = truncateAgentRunes(strings.TrimSpace(in.Query), agentStepQueryMax)
		}
	}
	return out
}

// agentClipLines 按整行把 s 截到 max 字节以内（保留开头）；单行超长时按 UTF-8 边界截断。返回是否截断。
func agentClipLines(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := s[:max]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		return cut[:i+1], true
	}
	for len(cut) > 0 && !utf8RuneStartAt(cut, len(cut)) {
		cut = cut[:len(cut)-1]
	}
	return cut, true
}

// utf8RuneStartAt 判断 s[:n] 之后的截断点是否落在完整字符边界上（s[n] 不是续字节）。
func utf8RuneStartAt(s string, n int) bool {
	if n >= len(s) {
		return true
	}
	return s[n]&0xC0 != 0x80
}

// agentBashOutputDetail 返回 bash tool_result 的输出摘要（给员工核对命令做了什么；给模型的结果不变）。
func agentBashOutputDetail(r *AgentShellResult) map[string]any {
	if r == nil {
		return nil
	}
	stdout, t1 := agentClipLines(r.Stdout, agentStepStdoutMax)
	stderr, t2 := agentClipLines(r.Stderr, agentStepStderrMax)
	o := map[string]any{"exitCode": r.ExitCode, "timedOut": r.TimedOut, "durationMs": r.DurationMS}
	if stdout != "" {
		o["stdout"] = stdout
	}
	if stderr != "" {
		o["stderr"] = stderr
	}
	if t1 || t2 || r.FullOutput != "" || r.FullStderr != "" {
		o["truncated"] = true
	}
	if r.FullOutput != "" {
		o["fullOutput"] = r.FullOutput
	}
	return map[string]any{"output": o}
}

// agentPlanReminderKey 是 finish 被退回时结果里的标记：同一任务只提醒一次（issue #4）。
const agentPlanReminderKey = "planUnfinished"

// agentPlanFinishReminder 按对话历史与本回合已记录的调用，判断这次 finish 是否先提醒模型更新计划：
// 最近一次成功的 update_plan 还有未完成项、且此前没有提醒过时返回未完成项数与 true。
// 只提醒，不替模型把计划标为完成（计划与实际执行不一致时，由模型决定更新计划或说明原因）。
func agentPlanFinishReminder(history []AgentMessage, recorded []TurnToolCall) (int, bool) {
	unfinished, reminded := 0, false
	note := func(name, content string, isError bool) {
		switch name {
		case AgentToolUpdatePlan:
			var r struct {
				OK    bool `json:"ok"`
				Done  int  `json:"done"`
				Total int  `json:"total"`
			}
			if !isError && json.Unmarshal([]byte(content), &r) == nil && r.OK {
				unfinished = r.Total - r.Done
			}
		case AgentToolFinish:
			if strings.Contains(content, agentPlanReminderKey) {
				reminded = true
			}
		}
	}
	names := map[string]string{}
	for _, m := range history {
		for _, b := range m.Content {
			switch b.Type {
			case "tool_use":
				names[b.ID] = b.Name
			case "tool_result":
				note(names[b.ToolUseID], b.Content, b.IsError)
			}
		}
	}
	for _, c := range recorded {
		note(c.CapabilityID, string(c.Result), false)
	}
	return unfinished, unfinished > 0 && !reminded
}
