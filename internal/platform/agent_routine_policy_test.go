package platform

import (
	"encoding/json"
	"testing"
)

// 定时任务触发的任务的计费用途与命令自主度（ADR-254、255）。
func TestRoutineBillingPurpose(t *testing.T) {
	cases := []struct {
		src  []string
		want string
	}{
		{[]string{SourceConsoleInput}, "personal"},
		{[]string{SourceConsoleInput, SourceSkillPrompt}, "skill"},
		{[]string{SourceRoutine}, "routine"},
		{[]string{SourceRoutine, SourceSkillPrompt}, "routine"},
		{[]string{SourceRoutine, SourceBrowserPage}, "routine"},
	}
	for _, c := range cases {
		if got := agentBillingPurpose(&Task{Source: c.src}); got != c.want {
			t.Errorf("%v → %s，want %s", c.src, got, c.want)
		}
	}
}

func TestRoutineBashAlwaysAsks(t *testing.T) {
	routine := &Task{Origin: TaskOriginAutonomous, Source: []string{SourceRoutine}}
	if m := agentBashModeFor(routine, true, false); m != agentBashApproval {
		t.Fatalf("定时任务触发的任务命令应先问员工，got %v", m)
	}
	// 会话级 "本次对话内都允许" 对定时任务不生效
	if m := agentBashModeFor(routine, true, true); m != agentBashApproval {
		t.Fatalf("会话规则不应放宽定时任务触发的任务，got %v", m)
	}
	// 读过外部内容后仍然是每次问
	tainted := &Task{Origin: TaskOriginAutonomous, Source: []string{SourceRoutine, SourceSandboxOutput}}
	if m := agentBashModeFor(tainted, true, true); m != agentBashApproval {
		t.Fatalf("got %v", m)
	}
	// 定时任务 + Skill prompt 等非工具输出来源：仍拒绝（与第 14.16.1 节一致）
	if m := agentBashModeFor(&Task{Origin: TaskOriginAutonomous, Source: []string{SourceRoutine, SourceSkillPrompt}}, true, false); m != agentBashDenied {
		t.Fatalf("got %v", m)
	}
	if m := agentBashModeFor(routine, false, false); m != agentBashDenied {
		t.Fatal("没有沙箱时不可用")
	}
	// 命令审批的选项不含 "本次对话内都允许"
	_, qs := agentBashApprovalQuestion(routine, "ls")
	for _, q := range qs {
		for _, o := range q["options"].([]string) {
			if o == agentBashApproveSession {
				t.Fatal("定时任务触发的任务不应提供本次对话内都允许")
			}
		}
	}
}

// 目录模式下定时任务工具也直接下发（员工在对话里说 "每天 9 点…" 时助理不用先搜索）。
func TestRoutineToolsAreCore(t *testing.T) {
	infos := []AgentToolInfo{}
	caps := []string{}
	for i := 0; i < agentDirectToolLimit+5; i++ {
		id := "crm.obj" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".query"
		caps = append(caps, id)
		infos = append(infos, AgentToolInfo{ID: id, Title: id})
	}
	for _, id := range agentRoutineCoreTools {
		caps = append(caps, id)
		infos = append(infos, AgentToolInfo{ID: id, Title: id})
	}
	ix := buildAgentToolDefs(AgentToolset{Caps: caps, BaseCaps: caps}, infos, agentRoutineCoreTools, false)
	if !ix.Catalog {
		t.Fatal("应进入目录模式")
	}
	found := 0
	for _, d := range ix.Defs {
		for _, id := range agentRoutineCoreTools {
			if d.CapabilityID == id {
				found++
			}
		}
	}
	if found != len(agentRoutineCoreTools) {
		t.Fatalf("定时任务工具直接下发 %d 个", found)
	}
}

// 确认卡的参数表按输入 Schema 的 title 显示字段名（业务化，不显示 name / schedule 等键名）。
func TestRoutineEditInputHasTitles(t *testing.T) {
	s := &Service{}
	for _, sp := range s.agentRoutineSpecs() {
		if sp.ID != "platform.agent.routine.create" && sp.ID != "platform.agent.routine.update" {
			continue
		}
		var in struct {
			Properties map[string]struct {
				Title string `json:"title"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(sp.Input, &in); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"name", "instruction", "schedule", "timezone"} {
			if in.Properties[k].Title == "" {
				t.Errorf("%s 的 %s 缺少 title", sp.ID, k)
			}
		}
	}
}
