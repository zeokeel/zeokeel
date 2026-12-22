package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 执行内核实现（第 20.3.7、20.3.8 节）：模型调用、工具分发、load_skill/finish/ask_user 元工具、
// 预算硬闸、回合与检查点、确认等待、事件与错误语义。模型/工具/执行器错误用业务语言，不向用户暴露能力 ID/内部栈。
//
// 事件（写入 agent_task_event，SSE platform.agent.task.events 按 seq 推送）：
//
//	turn_started / assistant_message / tool_started / tool_result / turn_completed / turn_failed / origin_changed
//
// 状态迁移（claim / done / failed / blocked / waiting_* / cancelled）由 TransitionTask 写 state_change 事件。

// 元工具名（不是能力；能力 ID 形如 platform.* / <app>.*，均带点，不会与下划线命名冲突）。
const (
	AgentToolLoadSkill = "load_skill"
	AgentToolFinish    = "finish"
	AgentToolAskUser   = "ask_user"
	AgentToolBash      = "bash"

	maxAgentSummaryLen   = 2000
	maxAgentEventTextLen = 4000
	maxAgentAskQuestions = 3
	maxAgentAskOptions   = 8
	maxAgentAskIDLen     = 200
	maxAgentAskTextLen   = 1000
	maxAgentAskOptionLen = 200
	maxAgentToolNameLen  = 200

	agentDeltaFlushInterval = 150 * time.Millisecond
	agentDeltaFlushBytes    = 400
	defaultAgentAskIDPref   = "ask"
)

// TaskEventOriginChanged 在任务来源由 user_directive 升级为 autonomous 时写入（如注入 skill_prompt，第 14.16.1 节）。
const TaskEventOriginChanged = "origin_changed"

const (
	agentLoadSkillSchema = `{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":100,"description":"要加载的 Skill 名称（见可加载的 Skill 索引）"}},"required":["name"],"additionalProperties":false}`
	agentFinishSchema    = `{"type":"object","properties":{"summary":{"type":"string","maxLength":2000,"description":"给用户的任务结果摘要（业务语言）"}},"additionalProperties":false}`
	agentBashSchema      = `{"type":"object","properties":{"command":{"type":"string","minLength":1,"maxLength":8000,"description":"要执行的 shell 命令（bash -lc；工作目录 /mnt/workspace；输出截断为 head/tail 摘要）"},"timeoutMs":{"type":"integer","minimum":1000,"maximum":600000,"description":"可选超时毫秒（默认 120000，最长 600000）"},"description":{"type":"string","maxLength":120,"description":"用一句中文概括这条命令在做什么（例如：统计 1 到 100 的质数、把报告转换成 Word），员工在对话里看到的是这句话"}},"required":["command"],"additionalProperties":false}`
	agentAskUserSchema   = `{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":3,"items":{"type":"object","properties":{"id":{"type":"string","minLength":1,"maxLength":200},"text":{"type":"string","minLength":1,"maxLength":1000},"options":{"type":"array","maxItems":8,"items":{"type":"string","maxLength":200}},"multiple":{"type":"boolean"},"allowContinue":{"type":"boolean"}},"required":["id","text"]}}},"required":["questions"],"additionalProperties":false}`
)

// 模型失败/预算失败的业务错误 reason（TaskError.Reason，写入 agent_task.error）。
const (
	ReasonModelUnavailable = "model_unavailable" // 模型未配置/不可用（不可重试）
	ReasonModelError       = "model_error"       // 模型调用失败（重试耗尽或不可重试错误）
)

// ---- AdvanceTask / RunTask ----

// AdvanceTask 推进一个回合：一次模型调用 + 其发起的工具调用（含 load_skill / finish / ask_user）。
// 任务不处于 running 时不做任何事，返回 Finished=true 的当前任务（幂等 no-op）；不存在返回 not_found。
// 模型错误：可重试错误会记一个 failed 回合并保持 running（由 RunTask 继续重试，累计 MaxModelFailures 次后 failed）；
// 预算超限置 failed(reason=budget_exhausted)；确认/审批返回转 waiting_approval；ask_user 转 waiting_user。
func (s *Service) AdvanceTask(ctx context.Context, taskID uuid.UUID) (*AgentAdvanceResult, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task.State != TaskRunning {
		return &AgentAdvanceResult{Task: task, Finished: true}, nil
	}
	start := time.Now()
	res, err := s.advanceRunningTask(ctx, task)
	if outcome, ok := agentTurnOutcome(res, err); ok {
		s.metrics().AgentTurn(outcome, time.Since(start)) // zeokeel_agent_turn_duration_seconds（第 15.7 节）
	}
	return res, err
}

// RunTask 循环推进任务直到离开 running（done/failed/blocked/waiting_*/cancelled）或 ctx 取消。
// ctx 取消时返回已完成的推进结果与 ctx.Err()（在途回合会被标记 failed，任务保持 running 交由恢复/重新领取）。
func (s *Service) RunTask(ctx context.Context, taskID uuid.UUID) (*AgentRunResult, error) {
	res := &AgentRunResult{}
	reload := func() {
		if t, err := s.GetTask(context.WithoutCancel(ctx), taskID); err == nil {
			res.Task = t
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			reload()
			return res, err
		}
		adv, err := s.AdvanceTask(ctx, taskID)
		if err != nil {
			if ctx.Err() != nil {
				reload()
				return res, ctx.Err()
			}
			var ce *contract.Error
			if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
				reload()
				return res, nil
			}
			reload()
			if res.Task != nil && res.Task.State != TaskRunning {
				return res, nil
			}
			return res, err
		}
		if adv != nil {
			if adv.Task != nil {
				res.Task = adv.Task
			}
			if adv.Turn != nil {
				res.Turns++
			}
			if adv.Finished {
				if res.Task != nil && res.Task.State == TaskRunning {
					// 理论上 Finished 时不应仍为 running；以 DB 最新状态为准重新判断，避免死循环。
					reload()
					if res.Task != nil && res.Task.State == TaskRunning {
						return res, fmt.Errorf("任务推进后仍为 running，停止继续推进")
					}
				}
				return res, nil
			}
		}
	}
}

func (s *Service) advanceRunningTask(ctx context.Context, task *Task) (*AgentAdvanceResult, error) {
	opts := s.agentRuntimeOptions()
	opts.AutoApprove = s.agentAutoApproveEnabled(ctx)
	taskID := task.ID
	now := s.d.Now()

	// 1) 先处理进程中断遗留的未完成回合（单任务单在途回合；见 20.3.9 / ADR-167）。
	turns, err := s.ListTurns(ctx, taskID)
	if err != nil {
		return nil, err
	}
	nextSeq := 1
	var stale *TurnRecord
	for i := range turns {
		if turns[i].Seq >= nextSeq {
			nextSeq = turns[i].Seq + 1
		}
		if stale == nil && (turns[i].State == TurnPending || turns[i].State == TurnStreaming) {
			stale = &turns[i]
		}
	}
	if stale != nil {
		if stale.HasSideEffect() || stale.HasUnresolvedSideEffect() {
			// 有副作用的未完成回合：不自动重做、也不丢弃记录；转 blocked 等人确认（无副作用时由下方 FailTurn 重试）。
			msg := defaultTaskErrorMessage(ReasonIncompleteEffect)
			if stale.HasSideEffect() && !stale.HasUnresolvedSideEffect() {
				msg = "上一回合包含有副作用的操作且尚未完成，为避免重复执行已暂停，请确认后继续"
			}
			updated, err := s.blockAgentTask(ctx, taskID, msg)
			if err != nil {
				return nil, err
			}
			return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
		}
		if _, err := s.FailTurn(ctx, FailTurnInput{TaskID: taskID, Seq: stale.Seq}); err != nil {
			if !agentIsTerminalErr(err) {
				return nil, err
			}
			cur, gerr := s.GetTask(ctx, taskID)
			if gerr != nil {
				return nil, gerr
			}
			return &AgentAdvanceResult{Task: cur, Finished: cur.State != TaskRunning}, nil
		}
		s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"seq": stale.Seq, "reason": "interrupted"})
		task, err = s.GetTask(ctx, taskID)
		if err != nil {
			return nil, err
		}
		if task.State != TaskRunning {
			return &AgentAdvanceResult{Task: task, Finished: true}, nil
		}
	}

	// 2) 每回合开始核对已加载 Skill（停用/撤回/换版）：移除失效 Skill、递增 tools_version、写 skill_revoked 事件。
	rec, err := s.ReconcileTaskSkills(ctx, taskID, nextSeq)
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.Task != nil {
		task = rec.Task
	}
	if task.State != TaskRunning {
		return &AgentAdvanceResult{Task: task, Finished: true}, nil
	}

	// 3) 已加载 Skill 的 prompt 注入前，按 14.16.1 把 skill_prompt 记入 source 并置 origin=autonomous。
	usedSkills, _, err := parseTaskUsedSkills(task.Used)
	if err != nil {
		return nil, err
	}
	if taskLoadedTeamSkill(usedSkills) { // 只有本人的个人技能时不降级来源（ADR-336）
		task, err = s.ensureTaskExternalSource(ctx, taskID, SourceSkillPrompt)
		if err != nil {
			return nil, err
		}
		if task.State != TaskRunning {
			return &AgentAdvanceResult{Task: task, Finished: true}, nil
		}
	}

	// 4) 预算与模型是否已配置。ADR-307：员工任务只按余额限制——不再补默认 maxModelCalls / maxTokens / maxWrites；
	// 显式预算照旧生效并按已追加份数放大（ADR-308 "继续"）；旧个人助理默认预算按未设置处理（ADR-310）。
	// 墙钟以首次开始执行为锚点，截止时间持久化在 used.deadlineAt、每回合不重置：未给 → 开始 + 单任务连续运行上限
	// （agent.task.max_active_minutes，默认 120 分钟）；显式值超过开始 + max(2h, 该设置) 时截断。到点不在此失败，
	// 而是在消息构造后做收尾调用（见下方 "任务上限与优雅收尾"）。
	grants := agentUsedBudgetGrants(task.Used)
	budget := dropLegacyAgentBudget(parseAgentBudget(task.Budget)).scaled(grants)
	limits := s.agentTaskLimits(ctx)
	anchor := now
	if stored := parseAgentUsedDeadline(task.Used); stored != nil {
		budget.DeadlineAt = stored
	} else {
		effectiveDeadline := anchor.Add(limits.ActiveWindow)
		if budget.DeadlineAt != nil {
			effectiveDeadline = *budget.DeadlineAt
		}
		if maxDeadline := anchor.Add(max(MaxAgentTaskDeadline, limits.ActiveWindow)); effectiveDeadline.After(maxDeadline) {
			effectiveDeadline = maxDeadline
		}
		budget.DeadlineAt = &effectiveDeadline
		if _, uerr := s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
			d := effectiveDeadline
			u.DeadlineAt = &d
			return nil
		}); uerr != nil {
			return nil, fmt.Errorf("持久化任务墙钟截止时间: %w", uerr)
		}
	}
	if opts.Model == nil {
		updated, err := s.failAgentTask(ctx, taskID, ReasonModelUnavailable, "AI 模型尚未配置或未启用，请联系平台管理员在「AI 模型」设置中检查配置")
		if err != nil {
			return nil, err
		}
		return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
	}

	// 5) 构造工具集 / 系统提示 / 消息（第 20.4.2 节四轮过滤）。
	p := agentPrincipalOf(task)
	infos, err := s.agentToolInfos(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("读取可调用能力目录: %w", err)
	}
	if isAgentSubtask(task) {
		infos = agentSubtaskQueryInfos(infos) // 子任务只读（ADR-469、501）
	}
	callable := make([]string, 0, len(infos))
	for _, info := range infos {
		callable = append(callable, info.ID)
	}
	sk, err := s.agentSkillRuntimeFor(ctx, task, callable)
	if err != nil {
		return nil, err
	}
	toolset := ComputeAgentToolset(AgentToolsetInput{
		AllowedCaps: task.AllowedCaps, CallableCaps: callable,
		AvailableSkills: sk.Available, LoadedSkills: sk.Loaded, WithheldCaps: sk.Withheld,
	})
	toolIx := buildAgentToolDefs(toolset, infos, agentRoutineCoreTools, agentBashAllowedForTask(task, opts)) // 定时任务工具直接下发（agent_routine_policy.go）
	toolDefs := toolIx.Defs
	system := buildAgentSystemPrompt(task, sk, agentBashAllowedForTask(task, opts), toolIx.Catalog)
	system += s.agentRefsTurn(ctx, task, sk.UsedMap, opts) // 输入框 / @ # 引用【本轮引用】（ADR-346）
	// 人设与记忆（ADR-256～258、343）：组织守则 → 助理身份 → 员工守则 →【记忆】索引小节（正文按需 memory_search）；记忆元工具。
	personaPrompt, memoryMessages, memoryDefs := s.agentPersonaTurn(ctx, task)
	system += personaPrompt
	toolDefs = append(toolDefs, memoryDefs...)
	toolDefs = append(toolDefs, agentCardToolDefs()...)        // 卡片元工具 present_chart / present_form（ADR-276、277）
	toolDefs = append(toolDefs, agentPlanToolDef())            // 计划清单 update_plan（ADR-328）
	toolDefs = append(toolDefs, agentSkillNoteToolDefs(sk)...) // 个人技能经验笔记 save_skill_note（ADR-336）
	system += agentPlanPrompt
	// 浏览器元工具（ADR-193）：在线下发三件套，离线只下发 browser_connect；关闭时不下发。
	if browserDefs, browserPrompt := s.agentBrowserTools(ctx, task); len(browserDefs) > 0 {
		toolDefs = append(toolDefs, browserDefs...)
		system += "\n【浏览器】\n" + browserPrompt
	}
	// 联网元工具（ADR-271～273）：搜索服务配置后下发 web_search；web_fetch 默认下发，管理员可关闭。
	// 我的 MCP 连接（ADR-341）：员工本人启用、本会话未关闭的外部 MCP 工具（agent_personal_mcp.go）。
	if mcpDefs, mcpPrompt := s.agentPersonalMCPTurn(ctx, task); len(mcpDefs) > 0 {
		toolDefs = append(toolDefs, mcpDefs...)
		system += mcpPrompt
	}
	nativeSearch, nativePrompt := s.agentNativeWebSearch(ctx, task, opts.Model) // 模型自带搜索（ADR-477）
	if webDefs, webPrompt := s.agentWebTools(ctx, task); len(webDefs) > 0 || nativePrompt != "" {
		toolDefs = append(toolDefs, webDefs...)
		system += "\n【联网】\n" + agentWebPromptJoin(nativePrompt, webPrompt)
	}
	// 文件元工具（ADR-311～314）：员工工作区可用时下发 read_file / list_files / search_files / edit_file / write_file。
	if fileDefs, filePrompt := s.agentFileTools(ctx, task); len(fileDefs) > 0 {
		toolDefs = append(toolDefs, fileDefs...)
		system += filePrompt
	}
	// 知识库（ADR-358）：只注入已授权知识库的名称、简介与顶层目录，按需用 kb_search / kb_read_page / kb_list 读取。
	if kbPrompt, kbDefs := s.agentKBTurn(ctx, task); len(kbDefs) > 0 {
		system += kbPrompt
		toolDefs = append(toolDefs, kbDefs...)
	}
	// 连接器（第 23.5.3 节，ADR-401～404）：每个连接器一行简介，使用说明按需 connector_guide 读取。
	if connPrompt, connDefs := s.agentConnectorTurn(ctx, task); len(connDefs) > 0 {
		system += connPrompt
		toolDefs = append(toolDefs, connDefs...)
	}
	// 工具技能（第 20.4.4.1 节，ADR-459）：随基础镜像提供，只有能执行命令时注入索引。
	system += s.agentToolSkillPrompt(ctx, task, agentBashAllowedForTask(task, opts))
	system += s.agentAutoRulePromptFor(ctx, task) // "总是允许" 规则段（ADR-266）
	// 多智能体（ADR-469）：子任务只保留只读工具并说明身份；主任务可派出子任务。
	if isAgentSubtask(task) {
		toolDefs = agentFilterSubtaskTools(toolDefs, toolIx.Known)
		system += agentSubtaskSystemPrompt
	} else {
		toolDefs = append(toolDefs, agentSpawnSubtasksToolDef())
		system += agentSpawnSubtasksPrompt
		// 任务工具（ADR-473）：spawn_task 派出的后台任务不再下发 spawn_task（只派一层）。
		taskDefs, err := s.agentTaskToolDefsFor(ctx, task)
		if err != nil {
			return nil, err
		}
		toolDefs = append(toolDefs, taskDefs...)
		system += agentTaskToolsPrompt
	}

	var baseMessages []AgentMessage
	cp, err := s.LatestCheckpoint(ctx, taskID)
	if err != nil {
		return nil, err
	}
	// 安全检查（审计 B2）：检查点之后存在未完成（failed/streaming/pending）且含副作用的回合时，不得从旧检查点重头重放
	// （即使该副作用有结果——它尚未进入检查点上下文）。直接 RunTask 重试也必须在此拦截，转 blocked 等人工确认。
	{
		cpSeq := 0
		if cp != nil {
			cpSeq = cp.TurnSeq
		}
		freshTurns, terr := s.ListTurns(ctx, taskID)
		if terr != nil {
			return nil, terr
		}
		for _, t := range freshTurns {
			if t.Seq > cpSeq && t.State != TurnDone && t.HasSideEffect() {
				updated, berr := s.blockAgentTask(ctx, taskID, "上一回合包含有副作用的操作且尚未完成（结果可能已落库），为避免重复执行已暂停任务；请确认结果后继续")
				if berr != nil {
					return nil, berr
				}
				return &AgentAdvanceResult{Task: updated, Turn: nil, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
		}
	}
	if cp != nil && len(bytes.TrimSpace(cp.Messages)) > 0 {
		baseMessages, err = decodeAgentMessages(cp.Messages)
		if err != nil {
			return nil, err
		}
		// 旧检查点若曾写入 external 资料（H1 修复前/兼容数据）先剥离：external 不持久化，每回合由当前已加载 Skill 重新构造。
		baseMessages = stripAgentExternalMessages(baseMessages)
		if len(baseMessages) == 0 {
			baseMessages = []AgentMessage{s.agentGoalMessage(ctx, task, opts)}
		}
	} else {
		// 个人助理多轮对话：从会话历史构建首回合消息（含之前问题/回答与本次用户消息）；无历史时退回 goal。
		// 本轮用户消息带附件段与图片块（ADR-431、432）；之前各轮的附件只留文字。
		if hist, herr := s.agentConversationHistory(ctx, task, 20); herr == nil && len(hist) > 0 {
			baseMessages = hist
			// 若历史末尾不是本次 goal（例如直接创建任务/历史写入延迟），追加本次 goal，避免模型看不到当前指令。
			last := hist[len(hist)-1]
			if last.Role != AgentRoleUser || strings.TrimSpace(agentFirstText(last)) != strings.TrimSpace(task.Goal) {
				baseMessages = append(baseMessages, s.agentGoalMessage(ctx, task, opts))
			} else {
				baseMessages[len(baseMessages)-1] = s.agentGoalMessage(ctx, task, opts)
			}
		} else {
			baseMessages = []AgentMessage{s.agentGoalMessage(ctx, task, opts)}
		}
	}

	// 任务上限与优雅收尾（ADR-307～309）：员工点 "继续" 后检查点末尾是收尾回复，先补一条 "员工选择继续"；
	// 到达上限（显式预算 / 单任务最高花费 / 墙钟 / 循环）时做收尾调用并 blocked；越过上下文阈值时先清理旧工具结果、再摘要压缩。
	// 模型自带搜索暂停（pause_turn，ADR-477）的回复以服务端工具块结尾：原样续写，不补提示。
	if n := len(baseMessages); n > 0 && baseMessages[n-1].Role == AgentRoleAssistant && !agentEndsWithServerTool(baseMessages[n-1]) {
		baseMessages = agentAppendUserNote(baseMessages, agentContinuePrompt)
	}
	usedNow := parseAgentUsedCounters(task.Used)
	costCap := limits.MaxCostMicros * int64(grants+1)
	var costUsed int64
	if limits.MaxCostMicros > 0 {
		if c, cerr := s.agentTaskCostMicros(ctx, taskID); cerr == nil {
			costUsed = c
		} else if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "统计任务花费失败，本回合不按单任务花费判定", "taskId", taskID.String(), "err", cerr)
		}
	}
	stopKind, stopDetail := agentBudgetExhaustedKind(budget, usedNow, now, costUsed, costCap, agentUsedBudgetStop(task.Used))
	if stopKind == "" {
		stopKind, stopDetail = agentDetectLoop(baseMessages, limits.LoopRepeat, limits.ErrorRepeat)
	}
	noProgress := agentNoProgress(baseMessages) // 查不到就尽快收敛（ADR-365；检索类空转 ADR-371）
	if stopKind == "" && noProgress.stop() {
		stopKind, stopDetail = agentStopNoProgress, fmt.Sprintf("连续 %d 轮没有查到新的信息", noProgress.Rounds)
	}
	if stopKind != "" {
		return s.agentWrapUp(ctx, task, opts, system, baseMessages, stopKind, stopDetail)
	}
	if managed, compacted, merr := s.agentManageContext(ctx, task, opts, limits, system, toolDefs, baseMessages); merr != nil {
		return nil, merr
	} else if compacted {
		cur, gerr := s.GetTask(ctx, taskID)
		if gerr != nil {
			return nil, gerr
		}
		return &AgentAdvanceResult{Task: cur, Finished: cur.State != TaskRunning}, nil
	} else {
		baseMessages = managed
	}

	// 已加载 Skill 的说明仅作为本次请求的临时外部资料消息（H1：不进入系统提示、不写入检查点，避免每回合重复追加
	// 与撤回后残留；审计复核）。baseMessages 保持为无 external 的历史/目标，检查点写 baseMessages。
	// read_file 读到的图片只在紧随其后的这次调用中交给支持看图的模型（ADR-311，agent_file_image.go）。
	requestMessages := append(append([]AgentMessage{}, s.agentAttachImages(ctx, task, baseMessages, agentModelSupportsImages(ctx, opts.Model, task))...), agentSkillExternalMessages(sk)...)
	requestMessages = append(requestMessages, memoryMessages...)
	if agentBudgetNear(budget, usedNow, now, limits.ActiveWindow, costUsed, costCap) {
		// 预算将尽（ADR-308）：只进本次请求末尾，不写检查点、不改系统提示前缀。
		requestMessages = agentAppendUserNote(requestMessages, agentNearLimitPrompt)
	} else if noProgress.nudge() {
		// 连续几轮没有新信息：只进本次请求末尾，请模型直接告诉员工没找到（ADR-365）。
		requestMessages = agentAppendUserNote(requestMessages, agentNoProgressPrompt)
	}

	// 6) 预算：预留一次模型调用（失败立即 failed budget_exhausted），计算本次 maxTokens。
	if _, err := s.reserveAgentModelCall(ctx, taskID, budget); err != nil {
		if ce := agentIsBudgetError(err); ce != nil { // 并发下才会走到（调用前已判定）：同样优雅收尾
			return s.agentWrapUp(ctx, task, opts, system, baseMessages, agentStopModelCalls, ce.Message)
		}
		return nil, err
	}
	// 显式 maxTokens 是软上限（ADR-307）：不再按余量压低单次输出上限（否则输出被截断、任务失败），超出后下一回合收尾。
	maxTokens := opts.MaxOutputTokens
	if maxTokens < 1 {
		maxTokens = 1
	}

	// 6.1) 每日 token 配额（assistant.max_tokens_per_day 最外层兜底，审计 H3）：调用前检查/原子预占；响应后结算。
	// 原子实现（AgentQuotaAtomic）：预占 maxTokens + prompt 估算；预占/读取失败均失败关闭，避免并发或故障下静默超额。
	// 非原子实现（兼容）：TokensToday 检查 + 响应后 AddTokens。
	var quotaReserved int64
	quotaSettled := false
	promptTokens := int64(agentEstimatePromptTokens(system, requestMessages, toolDefs))
	atomicQuota, _ := opts.Quota.(AgentQuotaAtomic)
	if opts.Quota != nil {
		if atomicQuota != nil {
			quotaReserved = int64(maxTokens) + promptTokens
			if qerr := atomicQuota.ReserveTokens(ctx, now, quotaReserved); qerr != nil {
				if ce := contract.AsError(qerr); ce != nil && ce.Code == contract.CodeRateLimited {
					// 只是在途预占占满（ADR-197）：短暂等待后重试本回合，不把任务判为「今日用完」。
					quotaReserved = 0
					return s.agentQuotaBusy(ctx, taskID, opts, ce)
				}
				msg := "暂时无法确认今天助理的使用量，任务已停止；请稍后重试或联系管理员"
				if ce := agentIsBudgetError(qerr); ce != nil {
					msg = "今天助理的使用量已达到平台上限，请明天再试或联系管理员调整"
				} else if s.d.Logger != nil {
					s.d.Logger.Warn("预占每日 token 配额失败，已拒绝本次调用", "error", qerr)
				}
				updated, ferr := s.failAgentTask(ctx, taskID, ReasonBudgetExhausted, msg)
				if ferr != nil {
					return nil, ferr
				}
				return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
			// 除正常结算外（含模型错误/取消/提前返回），释放本次预占（actual=0）。
			defer func() {
				if quotaReserved > 0 && !quotaSettled {
					bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
					if serr := atomicQuota.SettleTokens(bg, now, quotaReserved, 0); serr != nil && s.d.Logger != nil {
						s.d.Logger.Warn("释放每日 token 预占失败", "error", serr)
					}
					cancel()
				}
			}()
		} else {
			usedToday, limit, qerr := opts.Quota.TokensToday(ctx, now)
			if qerr != nil {
				// 失败关闭：无法确认用量时拒绝本次调用（审计 H3 残余“失败放行”）。
				updated, ferr := s.failAgentTask(ctx, taskID, ReasonBudgetExhausted, "暂时无法确认今天助理的使用量，任务已停止；请稍后重试或联系管理员")
				if ferr != nil {
					return nil, ferr
				}
				return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
			if limit > 0 && usedToday >= limit {
				updated, ferr := s.failAgentTask(ctx, taskID, ReasonBudgetExhausted,
					"今天助理的使用量已达到平台上限，请明天再试或联系管理员调整")
				if ferr != nil {
					return nil, ferr
				}
				return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
		}
	}
	// 6.2) 模型费用计费（20.5.5）：调用前预扣（按价目估算 prompt+maxTokens），响应后按实际 usage 结算；
	// 预算不足/价目缺失/预扣失败均失败关闭（不调用模型）；失败/取消路径 defer 按 0 用量释放预扣。
	var billRes *BillingReservation
	billSettled := false
	billModelID := ""
	var billBinding any
	if opts.Billing != nil {
		var modelID string
		var berr error
		if bf, ok := opts.Billing.(AgentBillingBindingFor); ok {
			modelID, billBinding, berr = bf.BillingBindingFor(ctx, agentModelPurpose(task))
		} else if bb, ok := opts.Billing.(AgentBillingBinding); ok {
			modelID, billBinding, berr = bb.BillingBinding(ctx)
		} else {
			modelID, berr = opts.Billing.BillingModel(ctx)
		}
		billModelID = modelID
		if berr != nil {
			updated, ferr := s.failAgentTask(ctx, taskID, ReasonModelUnavailable, "读取计费模型配置失败，已停止本次任务；请稍后重试或联系管理员")
			if ferr != nil {
				return nil, ferr
			}
			return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
		}
		if modelID != "" {
			purpose := agentBillingPurpose(task) // agent_routine_policy.go：routine / skill / personal
			res, rerr := s.reserveAgentBilling(ctx, task, modelID, purpose, promptTokens, int64(maxTokens))
			if rerr != nil {
				reason, msg := agentBillingFailMessage(rerr, "reserve")
				if s.d.Logger != nil {
					s.d.Logger.Warn("预扣模型费用失败", "taskId", taskID.String(), "model", modelID, "error", rerr)
				}
				if reason == ReasonBudgetExhausted { // 余额 / 预算不足（ADR-308）：尝试小额收尾调用，不够时直接给业务说明
					return s.agentWrapUp(ctx, task, opts, system, baseMessages, agentStopBalance, msg)
				}
				updated, ferr := s.failAgentTask(ctx, taskID, reason, msg)
				if ferr != nil {
					return nil, ferr
				}
				return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
			billRes = res
			defer func() {
				if billRes != nil && !billSettled {
					bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					if rerr := s.releaseAgentBilling(bg, billRes); rerr != nil && s.d.Logger != nil {
						s.d.Logger.Warn("释放模型费用预扣失败（等待超时回收）", "taskId", taskID.String(), "error", rerr)
					}
					cancel()
				}
			}()
		}
	}
	req := AgentModelRequest{Model: billModelID, Binding: billBinding, Purpose: agentModelPurpose(task), System: system, Messages: requestMessages, Tools: toolDefs, MaxTokens: maxTokens}
	req.WebSearch = nativeSearch

	// 7) 先记录回合（streaming）再调模型。
	turn, err := s.BeginTurn(ctx, BeginTurnInput{TaskID: taskID, Request: encodeAgentTurnRequest(req, task.ToolsVersion)})
	if err != nil {
		if agentIsTerminalErr(err) {
			cur, gerr := s.GetTask(ctx, taskID)
			if gerr != nil {
				return nil, gerr
			}
			return &AgentAdvanceResult{Task: cur, Finished: cur.State != TaskRunning}, nil
		}
		return nil, err
	}
	s.agentEmitEvent(ctx, taskID, TaskEventTurnStarted, map[string]any{
		"seq": turn.Seq, "toolsVersion": task.ToolsVersion, "toolCount": len(toolDefs),
		"heldCapabilities": len(toolset.HeldCaps), "skills": loadedSkillNames(sk.LoadedOrder),
	})

	// 8) 调模型。
	// 流式增量（ADR-326）：读流回调只写内存缓冲，后台协程约 150ms / 400 字节合并一批、一批一个事务写出；
	// 思考内容外送为 assistant_thinking_delta（ADR-325）。回合结束先等最后一批写完，再写 assistant_message。
	stream := startAgentTurnStream(context.WithoutCancel(ctx), turn.Seq, s.agentStreamEmitter(taskID), agentDeltaFlushInterval, agentDeltaFlushBytes)
	resp, modelErr := opts.Model.Stream(WithAgentThinkingSink(ctx, stream.Thinking), req, stream.Text)
	stream.Close()
	if modelErr != nil {
		if ctx.Err() != nil {
			// 取消/关机：后台把回合标记 failed，任务保持 running 交由恢复/重新领取；不写 failed/blocked。
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq, Response: json.RawMessage(`{"error":"任务已取消"}`)})
			cancel()
			reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			cur, _ := s.GetTask(reloadCtx, taskID)
			rc()
			if cur == nil {
				cur = task
			}
			return &AgentAdvanceResult{Task: cur, Turn: turn, Finished: false}, ctx.Err()
		}
		if ce := contract.AsError(modelErr); ce.Details != nil && ce.Details[contract.DetailContextOverflow] == true {
			return s.agentRecoverContextOverflow(ctx, task, turn, opts, agentContextWindow(ctx, opts.Model, task, limits), baseMessages)
		}
		return s.handleAgentModelError(ctx, task, turn, opts, budget, modelErr)
	}
	resp.Usage = agentUsageOrEstimate(resp, promptTokens) // 提供方未返回 usage 时按字节估算并标记（ADR-197）
	blocks, calls, modelText := normalizeAgentModelResponse(resp, turn.Seq)
	calls = resolveAgentToolCalls(calls, toolIx.Names)
	respRaw, _ := json.Marshal(AgentModelResponse{Content: blocks, StopReason: resp.StopReason, Usage: resp.Usage})
	amPayload := map[string]any{
		"seq": turn.Seq, "text": truncateAgentRunes(modelText, maxAgentEventTextLen), "stopReason": resp.StopReason, "toolCalls": agentEventToolUses(calls),
	}
	if cites := agentReplyCitations(blocks); cites != nil { // 回复引用的来源链接（ADR-481）
		amPayload["citations"] = cites
	}
	s.agentEmitEvent(ctx, taskID, TaskEventAssistantMessage, amPayload)

	// 9) 记账：模型已成功返回 → 先按实际 usage 结算模型费用（独立短上下文+重试，审计 H1/H2），再结算每日配额，
	// 最后 addAgentUsage；预算硬闸在记账之后。计费优先于配额：即使配额结算失败/响应后取消，模型费用也按实际入账。
	// 计费结算最终失败会写 platform.billing.settle 待对账审计并失败关闭（不执行工具）；defer 不重复释放。
	// 预算超限：不执行工具，回合完成但不写检查点，任务 failed budget_exhausted。
	acctCtx, acctCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer acctCancel()
	actualTokens := resp.Usage.InputTokens + resp.Usage.OutputTokens + resp.Usage.CacheReadTokens + resp.Usage.CacheWriteTokens
	if billRes != nil {
		billSettled = true
		if berr := s.settleAgentBillingWithRetry(acctCtx, billRes, resp.Usage); berr != nil {
			if s.d.Logger != nil {
				s.d.Logger.Warn("结算模型费用失败（已记录待对账审计）", "taskId", taskID.String(), "error", berr)
			}
			s.auditBillingSettleFailed(acctCtx, task.UserID, &task.ID, billRes, resp.Usage, berr)
			// 计费结算失败但模型已产生实际用量：每日配额仍按实际结算（避免 defer 按 0 释放导致配额少计）。
			if opts.Quota != nil {
				if atomicQuota != nil {
					quotaSettled = true
					if qerr := atomicQuota.SettleTokens(acctCtx, now, quotaReserved, actualTokens); qerr != nil && s.d.Logger != nil {
						s.d.Logger.Warn("计费结算失败后结算每日 token 配额也失败", "taskId", taskID.String(), "error", qerr)
					}
				} else if qerr := opts.Quota.AddTokens(acctCtx, now, actualTokens); qerr != nil && s.d.Logger != nil {
					s.d.Logger.Warn("计费结算失败后记录每日 token 用量也失败", "taskId", taskID.String(), "error", qerr)
				}
			}
			reason, msg := agentBillingFailMessage(berr, "settle")
			updated, ferr := s.failAgentTask(acctCtx, taskID, reason, msg)
			if ferr != nil {
				return nil, ferr
			}
			return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
		}
	}
	if opts.Quota != nil {
		if atomicQuota != nil {
			// 先标记已尝试结算，避免 defer 再按 0 释放（实际用量已发生；结算失败时宁可多计不可漏计）。
			quotaSettled = true
			if qerr := atomicQuota.SettleTokens(acctCtx, now, quotaReserved, actualTokens); qerr != nil {
				if s.d.Logger != nil {
					s.d.Logger.Warn("结算每日 token 用量失败", "error", qerr)
				}
				updated, ferr := s.failAgentTask(acctCtx, taskID, ReasonModelUnavailable, "记录每日 token 用量失败，已停止本次任务；请稍后重试或联系管理员")
				if ferr != nil {
					return nil, ferr
				}
				return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
		} else if qerr := opts.Quota.AddTokens(acctCtx, now, actualTokens); qerr != nil {
			// 兼容非原子实现：写入失败同样失败关闭（不能静默漏记后继续执行工具）。
			if s.d.Logger != nil {
				s.d.Logger.Warn("记录每日 token 用量失败", "error", qerr)
			}
			updated, ferr := s.failAgentTask(acctCtx, taskID, ReasonModelUnavailable, "记录每日 token 用量失败，已停止本次任务；请稍后重试或联系管理员")
			if ferr != nil {
				return nil, ferr
			}
			return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
		}
	}
	if _, err := s.addAgentUsage(ctx, taskID, resp.Usage); err != nil {
		return nil, err
	}
	// 模型自带搜索（ADR-477）：已返回结果的搜索写步骤事件、按次计量与审计，结果属外部内容。
	if t2, werr := s.agentNativeWebSearchTurn(ctx, task, turn.Seq, baseMessages, blocks); werr != nil {
		return nil, werr
	} else if t2 != nil {
		task = t2
	}
	// 显式 maxTokens 超出不在此拦截（ADR-307：软上限）；本回合工具照常执行，下一回合调用前收尾。

	// 10) 模型输出被截断（max_tokens）/拒绝生成：不得执行任何工具调用（即使响应里带了看似完整的 tool_use），
	// 否则截断的写操作参数可能产生副作用或以错误参数落库（审计 B1；对齐 14-ai-assistant「截断不执行工具」）。
	if resp.StopReason == "max_tokens" || resp.StopReason == "refusal" {
		reason, msg := "truncated", "模型输出超过单次上限被截断，请把任务拆小后重试"
		if resp.StopReason == "refusal" {
			reason, msg = "refusal", "模型拒绝生成该操作，请调整请求后重试"
		}
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq, Response: json.RawMessage(`{"error":"模型输出被截断或拒绝"}`)})
		cancel()
		s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"seq": turn.Seq, "reason": reason})
		updated, ferr := s.failAgentTask(ctx, taskID, ReasonModelError, msg)
		if ferr != nil {
			return nil, ferr
		}
		return &AgentAdvanceResult{Task: updated, Turn: turn, Finished: updated == nil || updated.State != TaskRunning}, nil
	}

	// 服务端工具循环暂停（pause_turn，ADR-477）：回复原样写入检查点，下一回合继续；连续续写超过上限时按本次回复收尾。
	if len(calls) == 0 && resp.StopReason == "pause_turn" && agentPauseResumes(baseMessages) < agentMaxPauseResumes {
		return s.agentResumePausedTurn(ctx, taskID, turn, baseMessages, blocks, respRaw, resp)
	}

	// 11) 无工具调用：收敛 done（finish 语义）。
	if len(calls) == 0 {
		nextMsgs := appendAgentNextMessages(baseMessages, blocks, nil)
		completed, cerr := s.CompleteTurn(ctx, CompleteTurnInput{
			TaskID: taskID, Seq: turn.Seq, Response: respRaw, ToolCalls: []TurnToolCall{}, CheckpointMessages: encodeAgentMessages(nextMsgs),
		})
		if cerr != nil {
			if agentIsTerminalErr(cerr) {
				cur, gerr := s.GetTask(ctx, taskID)
				if gerr != nil {
					return nil, gerr
				}
				return &AgentAdvanceResult{Task: cur, Turn: turn, Finished: cur.State != TaskRunning}, nil
			}
			return nil, cerr
		}
		s.agentEmitEvent(ctx, taskID, TaskEventTurnCompleted, map[string]any{
			"seq": turn.Seq, "stopReason": resp.StopReason, "toolCalls": 0,
			"inputTokens": resp.Usage.InputTokens, "outputTokens": resp.Usage.OutputTokens,
		})
		summary := truncateAgentRunes(strings.TrimSpace(modelText), maxAgentSummaryLen)
		updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
			TaskID: taskID, To: TaskDone, Trigger: TriggerComplete,
			Result: json.RawMessage(mustMarshalAgentResult(summary)),
		})
		if terr != nil {
			return nil, terr
		}
		if updated != nil && updated.State == TaskDone {
			s.appendAgentAssistantMessage(context.WithoutCancel(ctx), taskID, summary)
			s.registerAgentArtifacts(ctx, taskID)
			s.recordSkillSuccess(ctx, updated) // 技能最近一次成功使用（ADR-336）
		}
		return &AgentAdvanceResult{Task: updated, Turn: completed, Finished: true}, nil
	}

	// 11) 有工具调用：逐个分发（写前记录、副作用预算、确认/审批等待、finish/ask_user/load_skill、工具错误回灌模型）。
	return s.dispatchAgentTools(ctx, task, turn, baseMessages, blocks, calls, modelText, resp, respRaw, toolIx, opts, budget)
}

func loadedSkillNames(names []string) []string {
	if len(names) == 0 {
		return []string{}
	}
	return append([]string(nil), names...)
}

func agentEventToolUses(calls []agentToolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		out = append(out, map[string]any{"id": c.ID, "name": c.Name})
	}
	return out
}

func mustMarshalAgentResult(summary string) []byte {
	b, _ := json.Marshal(map[string]any{"summary": summary})
	return b
}

func encodeAgentMessages(msgs []AgentMessage) json.RawMessage {
	b, _ := json.Marshal(msgs)
	return rawJSON(b)
}

func appendAgentNextMessages(base []AgentMessage, blocks, resultBlocks []AgentContentBlock) []AgentMessage {
	out := append([]AgentMessage{}, base...)
	if len(blocks) == 0 {
		blocks = []AgentContentBlock{{Type: AgentBlockText, Text: ""}}
	}
	out = append(out, AgentMessage{Role: AgentRoleAssistant, Content: blocks})
	if len(resultBlocks) > 0 {
		out = append(out, AgentMessage{Role: AgentRoleUser, Content: resultBlocks})
	}
	return out
}

// handleAgentModelError 处理模型调用失败：记 failed 回合、累计 failures；可重试且未达上限 → 保持 running 由 RunTask 重试；
// 否则（不可重试或达到上限）任务 failed（reason=model_unavailable/model_error，业务语言，不暴露内部细节）。
func (s *Service) handleAgentModelError(ctx context.Context, task *Task, turn *TurnRecord, opts AgentRuntimeOptions, budget agentBudgetSpec, modelErr error) (*AgentAdvanceResult, error) {
	ce := contract.AsError(modelErr)
	retryable := agentModelErrorRetryable(modelErr)
	// 员工只看到业务化说明；原因记在平台日志里供排查（ADR-499）。
	s.d.Logger.WarnContext(ctx, "助理模型调用失败", "task", task.ID, "turn", turn.Seq, "retryable", retryable, "code", ce.Code, "err", modelErr)
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, ferr := s.FailTurn(bg, FailTurnInput{TaskID: task.ID, Seq: turn.Seq, Response: json.RawMessage(`{"error":"模型调用失败"}`)})
	cancel()
	if ferr != nil && !agentIsTerminalErr(ferr) {
		return nil, ferr
	}
	used, uerr := s.addAgentFailure(ctx, task.ID)
	if uerr != nil {
		return nil, uerr
	}
	s.agentEmitEvent(ctx, task.ID, TaskEventTurnFailed, map[string]any{
		"seq": turn.Seq, "reason": "model_error", "retryable": retryable, "failures": used.Failures,
	})
	if retryable && used.Failures < opts.MaxModelFailures {
		cur, gerr := s.GetTask(ctx, task.ID)
		if gerr != nil {
			return nil, gerr
		}
		if cur.State == TaskRunning {
			return &AgentAdvanceResult{Task: cur, Turn: turn, Finished: false}, nil
		}
		return &AgentAdvanceResult{Task: cur, Turn: turn, Finished: true}, nil
	}
	reason := ReasonModelError
	msg := "模型调用失败，请稍后重试"
	if !retryable {
		if ce.Code == contract.CodeUnavailable || ce.Code == contract.CodeUnauthenticated || ce.Code == contract.CodeForbidden {
			reason = ReasonModelUnavailable
			msg = "AI 模型尚未配置或暂不可用，请联系平台管理员在「AI 模型」设置中检查模型配置"
		} else if ce.Code == contract.CodeRateLimited {
			msg = "模型调用过于频繁，请稍后重试"
		}
	} else {
		msg = fmt.Sprintf("模型连续调用失败（%d 次），任务已停止，请稍后重试", used.Failures)
	}
	updated, terr := s.failAgentTask(ctx, task.ID, reason, msg)
	if terr != nil {
		return nil, terr
	}
	return &AgentAdvanceResult{Task: updated, Turn: turn, Finished: updated == nil || updated.State != TaskRunning}, nil
}

func agentModelErrorRetryable(err error) bool {
	var ce *contract.Error
	if errors.As(err, &ce) {
		switch ce.Code {
		case contract.CodeUnavailable:
			return ce.Retryable
		case contract.CodeRateLimited:
			return true
		case contract.CodeInvalidInput, contract.CodeForbidden, contract.CodeUnauthenticated, contract.CodeNotFound, contract.CodeValidationFailed:
			return false
		default:
			return ce.Retryable
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}
