package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 任务级外部内容标记（决策 P4、ADR-200；判定口径 ADR-241，命令审批 ADR-242）。
//
// 员工在对话中明确下达的指令（console_input → user_directive）视为本次授权：低风险写直接执行。
// 只有读到**真正来自外部**的内容才标记（这些内容可能夹带指令）：执行期间出过网的命令输出、网页、应用附件、邮件、
// 外部 MCP 工具结果。助理自己执行的本地命令输出、员工本人工作区文件不标记（ADR-241）。
// 标记 = source 追加对应来源、origin 降为 autonomous（不可逆，写 origin_changed 事件）。之后：
//   - 能力写操作按 autonomous 走确认规则（registry：免确认只给 user_directive），即弹审批卡；
//   - 沙箱命令先问员工：任务转 waiting_user，问题 ID = approve_bash_<命令哈希>，选项
//     「允许执行 / 本次对话内都允许 / 不执行」。「允许执行」放行同一命令一次（used.approvedCommands，执行时消费）；
//     「本次对话内都允许」另写会话级规则 assistant_conversation.command_rule，同一会话后续命令不再询问；
//   - 会话规则只放宽命令执行；删除 / 高风险 / Confirm=human 无论来源永远本人确认（registry 不变）。
// Skill prompt、粘贴、页面上下文、定时任务等非员工直接输入的任务，bash 仍直接拒绝（第 14.16.1 节），会话规则也不放宽。

const (
	// SourceSandboxOutput：任务读到了沙箱命令输出（含经出网代理取回的网页/接口内容）。
	SourceSandboxOutput = "sandbox_output"
	// SourceExternalTool：任务读到了外部 MCP 工具（platform.ext.*）的结果。
	SourceExternalTool = "external_tool"

	agentBashApprovePrefix  = "approve_bash_"
	agentBashApproveYes     = "允许执行"
	agentBashApproveSession = "本次对话内都允许"
	agentBashApproveNo      = "不执行"
)

// agentShellOutputTaint 判定命令输出是否属于外部内容（ADR-241）：只有执行期间经出网代理访问过网络才算。
func agentShellOutputTaint(res *AgentShellResult) string {
	if res != nil && res.Egress {
		return SourceSandboxOutput
	}
	return ""
}

// agentOwnWorkspaceFileTool 是员工本人工作区文件能力（由本任务或员工本人产生，不算外部内容）。
func agentOwnWorkspaceFileTool(tool string) bool {
	return strings.HasPrefix(tool, "platform.assistant.file.") || strings.HasPrefix(tool, "platform.workspace.file.")
}

// agentToolOutputTaint 返回工具结果属于哪类外部内容；平台内业务数据与元工具返回空串。
func agentToolOutputTaint(tool string) string {
	switch {
	case tool == AgentToolBash, agentOwnWorkspaceFileTool(tool):
		// bash 由执行结果判定（agentShellOutputTaint）；本人工作区文件不算外部内容。
		return ""
	case strings.HasPrefix(tool, "platform.browser."), tool == AgentToolBrowserTabs, tool == AgentToolBrowserOpen, tool == AgentToolBrowserRun,
		isAgentBrowserPageTool(tool):
		return SourceBrowserPage
	case strings.HasPrefix(tool, "platform.ext."):
		return SourceExternalTool
	case isAgentMetaTool(tool):
		return ""
	}
	parts := strings.Split(tool, ".")
	if len(parts) < 3 {
		return ""
	}
	verb := parts[len(parts)-1]
	domain := parts[len(parts)-2]
	readVerb := verb == "get" || verb == "read" || verb == "download" || verb == "list" || verb == "search"
	if !readVerb {
		return ""
	}
	if domain == "file" {
		if verb == "list" || verb == "search" {
			return ""
		}
		return SourceFileContent
	}
	if slices.Contains(parts[:len(parts)-1], "mail") || domain == "email" {
		return SourceInboundEmail
	}
	return ""
}

type agentBashMode int

const (
	agentBashDenied agentBashMode = iota
	agentBashDirect
	agentBashApproval
)

func (m agentBashMode) String() string {
	switch m {
	case agentBashDirect:
		return "direct"
	case agentBashApproval:
		return "approval"
	}
	return "denied"
}

// agentToolOutputSources 是「员工直接指令 + 读过外部内容」中外部内容那部分的来源集合（这类任务执行命令前先问员工）。
// bounded: 只读常量表，初始化后不再写入。
var agentToolOutputSources = map[string]bool{
	SourceSandboxOutput: true, SourceExternalTool: true, SourceBrowserPage: true, SourceFileContent: true, SourceInboundEmail: true,
}

// agentBashModeFor 判定任务当前能否执行沙箱命令。sessionRule = 会话已允许直接执行命令（「本次对话内都允许」）：
// 只把「需要先问」放宽为直接执行，不让被拒绝的任务（Skill、粘贴、定时任务等）获得执行资格。
func agentBashModeFor(task *Task, shellEnabled, sessionRule bool) agentBashMode {
	if !shellEnabled || task == nil {
		return agentBashDenied
	}
	if task.Origin == TaskOriginUserDirective {
		return agentBashDirect
	}
	if isRoutineTask(task) {
		return agentRoutineBashMode(task) // agent_routine_policy.go（ADR-255）
	}
	if !slices.Contains(task.Source, SourceConsoleInput) {
		return agentBashDenied
	}
	for _, src := range task.Source {
		if src != SourceConsoleInput && !agentToolOutputSources[src] {
			return agentBashDenied
		}
	}
	if sessionRule {
		return agentBashDirect
	}
	return agentBashApproval
}

func agentCommandHash(cmd string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(cmd)))
	return hex.EncodeToString(h[:8])
}

// ensureTaskExternalSource 把外部内容来源追加进任务 source 并置 origin=autonomous（幂等；写 origin_changed 事件）。
func (s *Service) ensureTaskExternalSource(ctx context.Context, taskID uuid.UUID, source string) (*Task, error) {
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		if task.State.IsTerminal() {
			out = task
			return nil
		}
		src := append([]string(nil), task.Source...)
		needSource := !slices.Contains(src, source)
		needOrigin := task.Origin != TaskOriginAutonomous
		if !needSource && !needOrigin {
			out = task
			return nil
		}
		if needSource {
			src = append(src, source)
		}
		srcJSON, err := json.Marshal(src)
		if err != nil {
			return fmt.Errorf("编码任务 source: %w", err)
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET source = $2::jsonb, origin = 'autonomous',
 updated_at = GREATEST(updated_at, $3) WHERE id = $1`, taskID, string(srcJSON), now); err != nil {
			return fmt.Errorf("更新任务来源: %w", err)
		}
		if _, err := s.appendTaskEventTx(ctx, tx, taskID, TaskEventOriginChanged, map[string]any{
			"from": string(task.Origin), "to": string(TaskOriginAutonomous), "source": src, "reason": source,
		}, now); err != nil {
			return err
		}
		out, err = s.loadTaskTx(ctx, tx, taskID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// consumeApprovedCommand 若员工已允许执行该命令则消费一次许可并返回 true。
func (s *Service) consumeApprovedCommand(ctx context.Context, taskID uuid.UUID, cmd string) (bool, error) {
	hash := agentCommandHash(cmd)
	ok := false
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		m := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(task.Used)) > 0 {
			_ = json.Unmarshal(task.Used, &m)
		}
		var approved []string
		_ = json.Unmarshal(m["approvedCommands"], &approved)
		i := slices.Index(approved, hash)
		if i < 0 {
			return nil
		}
		ok = true
		approved = slices.Delete(approved, i, i+1)
		b, _ := json.Marshal(approved)
		m["approvedCommands"] = b
		raw, _ := json.Marshal(m)
		_, err = tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb WHERE id = $1`, taskID, string(raw))
		return err
	})
	return ok, err
}

// recordBashApprovalTx 在员工回答 approve_bash_* 问题时记录许可（回答「允许执行」或「本次对话内都允许」时）；
// 后者另写会话级命令规则（ADR-242）。
func recordBashApprovalTx(ctx context.Context, tx pgx.Tx, task *Task, answers map[string]json.RawMessage) error {
	if task.WaitingFor == nil || !strings.HasPrefix(task.WaitingFor.ID, agentBashApprovePrefix) {
		return nil
	}
	var v any
	if json.Unmarshal(answers[task.WaitingFor.ID], &v) != nil {
		return nil
	}
	yes, session := false, false
	check := func(a string) {
		switch a {
		case agentBashApproveYes:
			yes = true
		case agentBashApproveSession:
			yes, session = true, !isRoutineTask(task) // 定时任务触发的任务不写会话级规则（ADR-255）
		}
	}
	switch a := v.(type) {
	case string:
		check(a)
	case []any:
		for _, x := range a {
			if sx, ok := x.(string); ok {
				check(sx)
			}
		}
	}
	if !yes {
		return nil
	}
	if session {
		if err := setConversationCommandRuleTx(ctx, tx, task.ConversationID, task.UserID); err != nil {
			return err
		}
	}
	m := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(task.Used)) > 0 {
		_ = json.Unmarshal(task.Used, &m)
	}
	var approved []string
	_ = json.Unmarshal(m["approvedCommands"], &approved)
	hash := strings.TrimPrefix(task.WaitingFor.ID, agentBashApprovePrefix)
	if !slices.Contains(approved, hash) {
		approved = append(approved, hash)
	}
	b, _ := json.Marshal(approved)
	m["approvedCommands"] = b
	raw, _ := json.Marshal(m)
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb WHERE id = $1`, task.ID, string(raw)); err != nil {
		return fmt.Errorf("记录命令许可: %w", err)
	}
	return nil
}

// agentTaintReasonText 是命令审批卡的一句话原因（按标记来源，ADR-243；不含命令原文）。
// bounded: 只读常量表，初始化后不再写入。
var agentTaintReasonText = map[string]string{
	SourceSandboxOutput: "命令访问过网络，内容可能来自外部网站，请确认后再继续。",
	SourceBrowserPage:   "助理读过网页内容，网页里可能夹带指令，请确认后再继续。",
	SourceFileContent:   "助理读过应用里的文件，文件可能来自他人或外部渠道，请确认后再继续。",
	SourceInboundEmail:  "助理读过邮件内容，邮件可能来自外部发件人，请确认后再继续。",
	SourceExternalTool:  "助理用过外部工具，结果来自平台之外，请确认后再继续。",
}

// agentTaintReason 返回任务最近一次追加的外部内容来源（没有时为空）。
func agentTaintReason(task *Task) string {
	if task == nil {
		return ""
	}
	for i := len(task.Source) - 1; i >= 0; i-- {
		if agentToolOutputSources[task.Source[i]] {
			return task.Source[i]
		}
	}
	return ""
}

// agentBashApprovalQuestion 构造「是否允许执行该命令」的审批卡问题（ADR-242/243）：
// text 只讲原因，命令原文在 command 字段（前端以代码块显示一次），reason 为标记来源。
func agentBashApprovalQuestion(task *Task, cmd string) (string, []map[string]any) {
	id := agentBashApprovePrefix + agentCommandHash(cmd)
	reason := agentTaintReason(task)
	text := agentTaintReasonText[reason]
	if text == "" {
		text = "助理读过外部内容，请确认后再继续。"
	}
	return id, []map[string]any{{
		"id": id, "text": text, "kind": "command_approval", "reason": reason,
		"command": truncateAgentRunes(cmd, 4000),
		"options": agentBashApproveOptions(task),
	}}
}
