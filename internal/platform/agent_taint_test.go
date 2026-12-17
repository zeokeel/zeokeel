package platform

import (
	"strings"
	"testing"
)

// 自主度（决策 P4、ADR-200/241）：只有真正来自外部的内容才标记（taint），后续写操作按 autonomous 走审批卡。
func TestAgentToolOutputTaint(t *testing.T) {
	cases := []struct {
		tool   string
		source string
	}{
		// bash 由执行结果是否出网判定（agentShellOutputTaint），工具名本身不标记
		{AgentToolBash, ""},
		{"platform.browser.page.read", SourceBrowserPage},
		{"platform.browser.navigate", SourceBrowserPage},
		{"platform.ext.github.search", SourceExternalTool},
		// 员工本人工作区文件由本任务或员工本人产生，不算外部内容（ADR-241）
		{"platform.assistant.file.get", ""},
		{"platform.workspace.file.read", ""},
		// 应用附件可能由他人或外部渠道上传
		{"crm.file.get", SourceFileContent},
		{"crm.file.download", SourceFileContent},
		{"platform.mail.message.get", SourceInboundEmail},
		{"platform.agent.mail.list", SourceInboundEmail},
		// 平台内业务数据与元工具不算外部内容
		{"crm.customer.query", ""},
		{"crm.customer.update", ""},
		{"platform.agent.task.get", ""},
		{AgentToolSearchCaps, ""},
		{AgentToolLoadSkill, ""},
		{"crm.file.upload", ""},
	}
	for _, c := range cases {
		if got := agentToolOutputTaint(c.tool); got != c.source {
			t.Errorf("%s → %q，want %q", c.tool, got, c.source)
		}
	}
}

// ADR-241：命令输出只有在执行期间出过网时才算外部内容。
func TestAgentShellOutputTaint(t *testing.T) {
	cases := []struct {
		name string
		res  *AgentShellResult
		want string
	}{
		{"python 计算并写文件", &AgentShellResult{ExitCode: 0, Stdout: "5050"}, ""},
		{"cat 本任务产生的文件", &AgentShellResult{ExitCode: 0, Stdout: "5050\n"}, ""},
		{"命令失败但没出网", &AgentShellResult{ExitCode: 1, Stderr: "No such file"}, ""},
		{"curl 外部网站", &AgentShellResult{ExitCode: 0, Stdout: "<html>", Egress: true}, SourceSandboxOutput},
		{"出网被拦截也算尝试出网", &AgentShellResult{ExitCode: 7, Egress: true}, SourceSandboxOutput},
		{"无结果", nil, ""},
	}
	for _, c := range cases {
		if got := agentShellOutputTaint(c.res); got != c.want {
			t.Errorf("%s：%q，want %q", c.name, got, c.want)
		}
	}
}

func TestAgentBashPolicy(t *testing.T) {
	cases := []struct {
		name        string
		origin      TaskOrigin
		source      []string
		sessionRule bool
		want        agentBashMode
	}{
		{"员工直接指令", TaskOriginUserDirective, []string{SourceConsoleInput}, false, agentBashDirect},
		{"读过联网命令输出", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSandboxOutput}, false, agentBashApproval},
		{"读过网页与文件", TaskOriginAutonomous, []string{SourceConsoleInput, SourceBrowserPage, SourceFileContent}, false, agentBashApproval},
		{"读过外部内容但本次对话内都允许", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSandboxOutput}, true, agentBashDirect},
		{"读过邮件且本次对话内都允许", TaskOriginAutonomous, []string{SourceConsoleInput, SourceInboundEmail}, true, agentBashDirect},
		{"加载了 Skill", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSkillPrompt}, false, agentBashDenied},
		{"加载了 Skill：会话规则也不放宽", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSkillPrompt}, true, agentBashDenied},
		{"粘贴内容", TaskOriginAutonomous, []string{SourceConsolePaste}, false, agentBashDenied},
		{"粘贴内容：会话规则也不放宽", TaskOriginAutonomous, []string{SourceConsolePaste}, true, agentBashDenied},
		{"定时任务触发", TaskOriginAutonomous, []string{SourceScheduled}, true, agentBashDenied},
	}
	for _, c := range cases {
		task := &Task{Origin: c.origin, Source: c.source}
		if got := agentBashModeFor(task, true, c.sessionRule); got != c.want {
			t.Errorf("%s：%v，want %v", c.name, got, c.want)
		}
		if got := agentBashModeFor(task, false, c.sessionRule); got != agentBashDenied {
			t.Errorf("%s：未启用沙箱应拒绝，got %v", c.name, got)
		}
	}
}

// ADR-242/243：命令审批问题——三个选项、一句话原因（按来源）、命令原文只放在 command 字段。
func TestAgentBashApprovalQuestion(t *testing.T) {
	cmd := "cd /mnt/workspace && ls -l sum.txt && cat sum.txt"
	cases := []struct {
		name   string
		source []string
		reason string
		text   string
	}{
		{"联网命令", []string{SourceConsoleInput, SourceSandboxOutput}, SourceSandboxOutput, "命令访问过网络"},
		{"网页", []string{SourceConsoleInput, SourceBrowserPage}, SourceBrowserPage, "网页"},
		{"应用附件", []string{SourceConsoleInput, SourceFileContent}, SourceFileContent, "文件"},
		{"邮件", []string{SourceConsoleInput, SourceInboundEmail}, SourceInboundEmail, "邮件"},
		{"外部工具", []string{SourceConsoleInput, SourceExternalTool}, SourceExternalTool, "外部工具"},
		{"多种来源取最近一次", []string{SourceConsoleInput, SourceBrowserPage, SourceSandboxOutput}, SourceSandboxOutput, "命令访问过网络"},
	}
	for _, c := range cases {
		id, qs := agentBashApprovalQuestion(&Task{Source: c.source}, cmd)
		if !strings.HasPrefix(id, agentBashApprovePrefix) || len(qs) != 1 {
			t.Fatalf("%s：问题 ID/数量异常 %s %d", c.name, id, len(qs))
		}
		q := qs[0]
		if q["id"] != id || q["kind"] != "command_approval" || q["command"] != cmd || q["reason"] != c.reason {
			t.Errorf("%s：问题字段异常 %+v", c.name, q)
		}
		text, _ := q["text"].(string)
		if !strings.Contains(text, c.text) || strings.Contains(text, cmd) || strings.Contains(text, "\n") {
			t.Errorf("%s：原因应是一句话且不重复命令：%q", c.name, text)
		}
		opts, _ := q["options"].([]string)
		if len(opts) != 3 || opts[0] != agentBashApproveYes || opts[1] != agentBashApproveSession || opts[2] != agentBashApproveNo {
			t.Errorf("%s：选项应为 允许执行 / 本次对话内都允许 / 不执行：%v", c.name, opts)
		}
	}
}
