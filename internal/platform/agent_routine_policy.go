package platform

import "slices"

// 定时任务触发的任务的自主度与计费用途（第 21.13.3 节，ADR-254、255）。

// isRoutineTask 报告任务是否由定时任务创建（source 含 routine）。
func isRoutineTask(task *Task) bool {
	return task != nil && slices.Contains(task.Source, SourceRoutine)
}

// agentRoutineBashMode：定时任务触发的任务的命令每次都先问员工；会话级 "本次对话内都允许" 不生效。
// 来源只能是 routine 与工具输出类外部内容；混入 Skill prompt 等其他来源时仍拒绝（第 14.16.1 节）。
func agentRoutineBashMode(task *Task) agentBashMode {
	for _, src := range task.Source {
		if src != SourceRoutine && !agentToolOutputSources[src] {
			return agentBashDenied
		}
	}
	return agentBashApproval
}

// agentBashApproveOptions 是命令审批卡的选项：定时任务触发的任务不提供 "本次对话内都允许"。
func agentBashApproveOptions(task *Task) []string {
	if isRoutineTask(task) {
		return []string{agentBashApproveYes, agentBashApproveNo}
	}
	return []string{agentBashApproveYes, agentBashApproveSession, agentBashApproveNo}
}

// agentBillingPurpose 返回模型调用的计费用途：定时任务触发的任务记 routine（ADR-254），加载过 Skill 的记 skill，其余 personal。
// agentModelPurpose 是任务模型调用的用途（按用途选用模型，ADR-279）：定时任务触发的为 routine，其余（含 Skill）为 personal。
func agentModelPurpose(task *Task) string {
	if isRoutineTask(task) {
		return "routine"
	}
	return "personal"
}

func agentBillingPurpose(task *Task) string {
	switch {
	case isRoutineTask(task):
		return "routine"
	case task != nil && slices.Contains(task.Source, SourceSkillPrompt):
		return "skill"
	}
	return "personal"
}

// agentCallBillingPurpose 是一次计量调用记账的用途：light 用途的辅助调用（会话标题等）记 light，
// 其余按任务来源（ADR-365）。
func agentCallBillingPurpose(task *Task, req *AgentModelRequest) string {
	if req != nil && req.Purpose == "light" {
		return "light"
	}
	return agentBillingPurpose(task)
}

// agentRoutineCoreTools 在目录模式下也直接下发给模型的定时任务工具：员工说 "每个工作日 9 点帮我…" 时助理无需先搜索
// （新建 / 修改 / 删除在 Agent 通道一律弹确认卡，ADR-252）。
var agentRoutineCoreTools = []string{"platform.agent.routine.create", "platform.agent.routine.list"}
