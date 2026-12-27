package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// dispatchAgentTools 分发一个模型回复中的全部工具调用：
//   - 写前记录（RecordTurnToolCalls）：有副作用调用在真正执行前落库（SideEffect=true、无 Result），崩溃/取消时恢复扫描可识别「有副作用无结果」；
//   - 副作用工具调用前预算硬闸（maxWrites）；工具失败作为 tool_result 返回模型，不自动重放；副作用调用的结果以记录为准；
//   - confirmation_required / confirmation_pending / pending_approval → 记录 pending 调用与 skipped 调用，回合保持 streaming，
//     任务 running→waiting_approval（waiting_for={type:approval,id=...}；确认/审批恢复由后续批次回灌结果）；
//   - load_skill：LoadTaskSkill + 追加 skill_prompt 来源并置 autonomous（同回合后续调用即按 autonomous 走确认规则）；
//   - finish：写工具结果、完成回合并检查点，running→done（result.summary）；
//   - ask_user：写工具结果、完成回合并检查点，running→waiting_user（waiting_for={type:user,id=第一题 id}）；
//   - 无终止：写工具结果、完成回合与检查点，返回 Finished=false 供 RunTask 继续下一回合。
func (s *Service) dispatchAgentTools(ctx context.Context, task *Task, turn *TurnRecord, baseMessages []AgentMessage, blocks []AgentContentBlock,
	calls []agentToolCall, modelText string, resp *AgentModelResponse, respRaw json.RawMessage, toolIx agentToolIndex,
	opts AgentRuntimeOptions, budget agentBudgetSpec) (*AgentAdvanceResult, error) {
	taskID := task.ID
	infoByName := toolIx.Known
	curTask := task
	recorded := make([]TurnToolCall, 0, len(calls))
	resultBlocks := make([]AgentContentBlock, 0, len(calls))
	stopped := ""       // "" | confirmation | approval | finish | ask_user | budget
	stoppedReason := "" // 给 skipped 调用的原因
	waiting := (*WaitingFor)(nil)
	finishSummary := ""
	ended := false // 任务已被外部取消/终态，或记录失败需停止
	formSeq := 0   // 本回合 present_form 序号（表单 ID form_<回合>_<序号>）

	// persist 记录当前已落库的工具调用；任务终止/消失时返回 ended=true。
	persist := func() (bool, error) {
		if _, err := s.RecordTurnToolCalls(ctx, taskID, turn.Seq, recorded); err != nil {
			if agentIsTerminalErr(err) {
				return true, nil
			}
			return false, fmt.Errorf("记录工具调用: %w", err)
		}
		return false, nil
	}
	emitToolStarted := func(call agentToolCall, title string, sideEffect bool) {
		payload := map[string]any{
			"turnSeq": turn.Seq, "callId": call.ID, "capabilityId": call.Name, "title": title, "sideEffect": sideEffect,
		}
		for k, v := range agentStepStartDetail(call) { // 命令 / 查找关键词（ADR-329）
			payload[k] = v
		}
		s.agentEmitEvent(ctx, taskID, TaskEventToolStarted, payload)
	}
	emitToolResult := func(call agentToolCall, sideEffect bool, ok bool, extra map[string]any) {
		payload := map[string]any{"turnSeq": turn.Seq, "callId": call.ID, "capabilityId": call.Name, "sideEffect": sideEffect, "ok": ok}
		for k, v := range extra {
			payload[k] = v
		}
		s.agentEmitEvent(ctx, taskID, TaskEventToolResult, payload)
	}

	metaTitle := func(name string) string {
		switch name {
		case AgentToolLoadSkill:
			return "加载 Skill"
		case AgentToolFinish:
			return "提交结果"
		case AgentToolAskUser:
			return "向用户提问"
		case AgentToolBash:
			return "执行命令"
		case AgentToolSearchCaps:
			return "查找可用操作"
		case AgentToolDescribeCap:
			return "查看操作参数"
		case AgentToolSpawnTask:
			return "派出后台任务"
		case AgentToolTaskStatus:
			return "查看任务进度"
		case AgentToolWaitUntil:
			return "定时等待"
		case AgentToolShellExec:
			return "后台执行命令"
		case AgentToolShellOutput:
			return "查看后台命令"
		case AgentToolShellKill:
			return "终止后台命令"
		}
		return name
	}
	// 先持久化模型响应（assistant text/tool_use）：任何失败/取消/等待后的恢复都需要它来重建成对消息（B2/H4-2）。
	if _, rerr := s.RecordTurnResponse(ctx, taskID, turn.Seq, respRaw); rerr != nil {
		return nil, rerr
	}

callLoop:
	for i := range calls {
		call := calls[i]
		if err := ctx.Err(); err != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			// 保留已持久化的 assistant 响应（RecordTurnResponse），以便确认继续时重建 tool_use/tool_result 配对。
			_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq})
			cancel()
			reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			cur, _ := s.GetTask(reloadCtx, taskID)
			rc()
			if cur == nil {
				cur = task
			}
			return &AgentAdvanceResult{Task: cur, Turn: turn, ToolCalls: recorded, Finished: false}, ctx.Err()
		}
		if stopped != "" {
			sideEffect := false
			if info, ok := infoByName[call.Name]; ok {
				sideEffect = info.Kind != contract.KindQuery
			}
			rec, rb := agentSkippedToolCall(call, sideEffect, stopped, stoppedReason)
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, rb)
			emitToolResult(call, sideEffect, false, map[string]any{"skipped": true, "reason": stoppedReason})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 子任务只读（ADR-469）：未下发的工具即使被调用也不执行 ----
		if isAgentSubtask(curTask) && !agentSubtaskToolAllowed(call.Name, infoByName) {
			rec, rb := agentMetaToolError(call, "子任务不能使用「"+call.Name+"」：子任务只做查询与阅读；需要执行命令、修改数据或询问员工的事，请写进结论交给主助理")
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, rb)
			emitToolResult(call, false, false, map[string]any{"error": true})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}
		// ---- 派出子任务（ADR-469）：创建只读子任务，本任务转 waiting_external，全部结束后由子任务交回结论 ----
		if call.Name == AgentToolSpawnSubtasks {
			emitToolStarted(call, "派出子任务", false)
			var raw []byte
			isErr := false
			specs, perr := agentParseSpawnSubtasks(call.Input)
			if perr == nil && call.InputError != "" {
				perr = errors.New(call.InputError)
			}
			if perr != nil {
				raw, _ = json.Marshal(map[string]any{"error": map[string]any{"code": string(contract.CodeValidationFailed), "message": perr.Error()}})
				isErr = true
			} else if kids, serr := s.agentSpawnSubtasks(ctx, curTask, specs, infoByName); serr != nil {
				raw, _ = json.Marshal(map[string]any{"error": map[string]any{"code": string(contract.AsError(serr).Code), "message": contract.AsError(serr).Message}})
				isErr = true
			} else {
				list := make([]map[string]any, 0, len(kids))
				for _, k := range kids {
					list = append(list, map[string]any{"taskId": k.ID.String(), "title": agentSubtaskTitle(k.Goal)})
				}
				raw, _ = json.Marshal(map[string]any{"subtasks": list,
					"message": fmt.Sprintf("已派出 %d 个子任务并行执行；全部结束后结论会以【子任务结果】交给你，在此之前不需要做别的。", len(kids))})
				stopped, stoppedReason = "subtasks", "waiting_subtasks"
			}
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
			emitToolResult(call, false, !isErr, map[string]any{"subtasks": len(specs)})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}
		// ---- 任务工具（ADR-473）：spawn_task / task_status / wait_until；wait_until 使本回合结束后进入定时等待 ----
		// ---- 后台命令查看 / 终止：shell_output / shell_kill（shell_exec 与 bash 同走命令门控，见下方元工具分支） ----
		if isAgentTaskTool(call.Name) || call.Name == AgentToolShellOutput || call.Name == AgentToolShellKill {
			emitToolStarted(call, metaTitle(call.Name), false)
			var raw []byte
			var isErr bool
			var wait *WaitingFor
			var terr error
			if isAgentTaskTool(call.Name) {
				raw, isErr, wait, terr = s.agentRunTaskTool(ctx, curTask, call, len(baseMessages))
			} else {
				raw, isErr, terr = s.agentRunShellReadTool(ctx, curTask, call)
			}
			if terr != nil {
				return nil, terr
			}
			if wait != nil {
				waiting = wait
				stopped, stoppedReason = "wait", "waiting_timer"
			}
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
			emitToolResult(call, false, !isErr, map[string]any{"error": isErr})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 浏览器元工具（ADR-193）：同步执行；域级授权与写请求确认在对话中等待员工 ----
		// ---- 记忆元工具（ADR-257、258）：只读写本人记忆；保存后对话里显示「已记住」并可撤销 ----
		// ---- 连接器元工具（第 23.5.3 节，ADR-401～404）：只读 / 对内写在沙箱执行；对外改走 connector_send；需要授权时等员工 ----
		if isAgentConnectorTool(call.Name) {
			emitToolStarted(call, s.agentConnectorToolTitle(call), false)
			co := s.runAgentConnectorTool(ctx, curTask, call)
			if co.External {
				if t2, terr := s.ensureTaskExternalSource(ctx, taskID, SourceExternalTool); terr != nil {
					return nil, terr
				} else if t2 != nil {
					curTask = t2
				}
			}
			if co.Wait != nil && co.Wait.Type == WaitingConfirmation {
				// 对外发送闸门（ADR-405）：与能力确认一致，记录未决调用（无结果），员工决定后由 ResumeAgentWaitingResult 回灌逐项结果。
				recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true})
			} else {
				recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: co.SideEffect, Result: rawJSON(co.Raw)})
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(co.Raw), co.IsError))
			}
			extra := co.Extra
			if extra == nil {
				extra = map[string]any{}
			}
			if co.Title != "" {
				extra["title"] = co.Title
			}
			if co.Wait != nil {
				waiting = co.Wait
				if co.Wait.Type == WaitingUser {
					stopped, stoppedReason = "ask_user", "waiting_user"
					extra["status"], extra["questionId"], extra["questions"] = "waiting_user", co.Wait.ID, co.Questions
				} else {
					stopped, stoppedReason = "confirmation", "waiting_confirmation"
					extra["status"] = "waiting_confirmation"
				}
			}
			emitToolResult(call, co.SideEffect, !co.IsError, extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}
		// ---- 知识库元工具（ADR-358）：只读本人可查阅的知识库；不视为外部内容 ----
		if isAgentKBTool(call.Name) {
			emitToolStarted(call, agentKBToolTitle(call), false)
			kr := s.runAgentKBTool(ctx, curTask, call)
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(kr.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(kr.Raw), kr.IsError))
			emitToolResult(call, false, !kr.IsError, kr.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}
		if isAgentMemoryTool(call.Name) {
			emitToolStarted(call, agentMemoryToolTitle(call), false)
			mr := s.runAgentMemoryTool(ctx, curTask, call)
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(mr.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(mr.Raw), mr.IsError))
			emitToolResult(call, false, !mr.IsError, mr.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 卡片元工具（ADR-276、277）：present_chart 只展示；present_form 等员工填写（同 ask_user 进入 waiting_user）----
		// ---- 计划清单（ADR-328）：整表替换，不计写操作、不弹确认；tool_result.plan 给界面 ----
		// ---- 技能经验笔记（ADR-336）：只写本人的、本任务已加载的个人技能；不计写操作、不弹确认 ----
		if call.Name == AgentToolSaveSkillNote {
			emitToolStarted(call, "记下技能经验", false)
			no := s.runSaveSkillNote(ctx, curTask, call)
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(no.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(no.Raw), no.IsError))
			emitToolResult(call, false, !no.IsError, no.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		if call.Name == AgentToolUpdatePlan {
			emitToolStarted(call, "更新计划", false)
			po := runAgentPlanTool(call)
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(po.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(po.Raw), po.IsError))
			emitToolResult(call, false, !po.IsError, po.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		if isAgentCardTool(call.Name) {
			emitToolStarted(call, agentCardToolTitle(call.Name), false)
			co := runAgentCardTool(call, turn.Seq, &formSeq, toolIx)
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(co.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(co.Raw), co.IsError))
			if co.WaitingID != "" {
				waiting = &WaitingFor{Type: WaitingUser, ID: co.WaitingID}
				stopped, stoppedReason = "ask_user", "waiting_user"
			}
			emitToolResult(call, false, !co.IsError, co.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 文件元工具（ADR-311～314）：只在员工工作区内读写；不弹卡、不计写操作、按无副作用记录（agent_file_tools.go）----
		if isAgentFileTool(call.Name) {
			emitToolStarted(call, agentFileToolTitle(call), false)
			fr := s.runAgentFileTool(ctx, curTask, call, agentModelSupportsImages(ctx, opts.Model, curTask))
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(fr.Raw)})
			rb := agentToolResultBlock(call.ID, string(fr.Raw), fr.IsError)
			rb.ImageRef = fr.ImageRef
			resultBlocks = append(resultBlocks, rb)
			emitToolResult(call, false, !fr.IsError, fr.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 我的 MCP 连接（ADR-341）：不弹卡；取到结果后任务标记 external_tool；时间线带 mcp 字段（agent_personal_mcp.go）----
		if isAgentPersonalMCPTool(call.Name) {
			started := map[string]any{"turnSeq": turn.Seq, "callId": call.ID, "capabilityId": call.Name, "title": "调用外部工具", "sideEffect": false}
			if tools, terr := s.agentPersonalMCPTools(ctx, curTask); terr == nil {
				if t, _, _ := resolveAgentPersonalMCPCall(call, tools); t != nil {
					started["title"] = agentPersonalToolTitle(t)
					started["mcp"] = map[string]any{"connectionId": t.ServerID, "connection": t.Connection, "tool": t.Tool, "toolTitle": t.Title}
					// 在电脑环境里运行的连接冷启动：先显示"正在启动「xx」…"，结果事件再给出工具标题（ADR-416）
					if title, cold := agentPersonalMCPColdStart(s.d.PersonalMCP, t, call.Name); cold {
						started["title"] = title
					}
				}
			}
			s.agentEmitEvent(ctx, taskID, TaskEventToolStarted, started)
			mo := s.runAgentPersonalMCPTool(ctx, curTask, call)
			if mo.External {
				if t2, terr := s.ensureTaskExternalSource(ctx, taskID, SourceExternalTool); terr != nil {
					return nil, terr
				} else if t2 != nil {
					curTask = t2
				}
			}
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: mo.SideEffect, Result: rawJSON(mo.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(mo.Raw), mo.IsError))
			extra := mo.Extra
			if extra == nil {
				extra = map[string]any{}
			}
			if mo.Title != "" {
				extra["title"] = mo.Title
			}
			emitToolResult(call, mo.SideEffect, !mo.IsError, extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 联网元工具（ADR-271～273）：结果属外部内容，取到内容后任务标记 browser_page（agent_runtime_web.go）----
		if isAgentWebTool(call.Name) {
			emitToolStarted(call, agentWebToolTitle(call), false)
			wr := s.runAgentWebTool(ctx, curTask, call)
			if wr.External {
				if t2, terr := s.ensureTaskExternalSource(ctx, taskID, SourceBrowserPage); terr != nil {
					return nil, terr
				} else if t2 != nil {
					curTask = t2
				}
			}
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(wr.Raw)})
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(wr.Raw), wr.IsError))
			emitToolResult(call, false, !wr.IsError, wr.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		if isAgentBrowserTool(call.Name) {
			emitToolStarted(call, agentBrowserToolTitle(call), agentBrowserToolSideEffect(call.Name))
			br := s.runAgentBrowserToolImages(ctx, curTask, call, agentModelSupportsImages(ctx, opts.Model, curTask))
			if br.Wait != nil { // 站点授权：先问员工（ADR-293），与命令审批相同的 waiting_user 流程
				recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(br.Raw)})
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(br.Raw), false))
				waiting = &WaitingFor{Type: WaitingUser, ID: br.Wait.QuestionID}
				stopped, stoppedReason = "ask_user", "waiting_user"
				emitToolResult(call, false, true, map[string]any{"status": "waiting_user", "questionId": br.Wait.QuestionID, "questions": br.Wait.Questions, "browser": br.Extra["browser"]})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue
			}
			if br.External {
				// 网页内容属于外部内容（P4）：任务 source 追加 browser_page，同回合后续写操作按 autonomous 判定。
				if t2, terr := s.ensureTaskExternalSource(ctx, taskID, SourceBrowserPage); terr != nil {
					return nil, terr
				} else if t2 != nil {
					curTask = t2
				}
			}
			recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: br.SideEffect, Result: rawJSON(br.Raw)})
			brb := agentToolResultBlock(call.ID, string(br.Raw), br.IsError)
			brb.ImageRef = br.ImageRef // 截图：只存工作区路径，调用模型前按需加载（ADR-311、ADR-471）
			resultBlocks = append(resultBlocks, brb)
			emitToolResult(call, br.SideEffect, !br.IsError, br.Extra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// ---- 目录工具（ADR-195）：search_capabilities / describe_capability 只读；invoke_capability 改写为对应能力调用 ----
		switch call.Name {
		case AgentToolSearchCaps, AgentToolDescribeCap:
			emitToolStarted(call, metaTitle(call.Name), false)
			var rec TurnToolCall
			var rb AgentContentBlock
			var in struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
				Tool  string `json:"tool"`
			}
			if call.InputError != "" || json.Unmarshal(call.Input, &in) != nil {
				rec, rb = agentMetaToolError(call, "参数不合法")
			} else if call.Name == AgentToolSearchCaps {
				raw, _ := json.Marshal(map[string]any{"results": agentSearchCapabilities(toolIx, in.Query, in.Limit), "total": len(toolIx.Order)})
				rec = TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(raw)}
				rb = agentToolResultBlock(call.ID, string(raw), false)
			} else if d, ok := agentDescribeCapability(toolIx, in.Tool); ok {
				raw, _ := json.Marshal(d)
				rec = TurnToolCall{ID: call.ID, CapabilityID: call.Name, Result: rawJSON(raw)}
				rb = agentToolResultBlock(call.ID, string(raw), false)
			} else {
				rec, rb = agentMetaToolError(call, "没有这个操作，请先用 search_capabilities 查找")
			}
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, rb)
			emitToolResult(call, false, !rb.IsError, nil)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		case AgentToolInvokeCap:
			var in struct {
				Tool  string          `json:"tool"`
				Input json.RawMessage `json:"input"`
			}
			id, ok := "", false
			if call.InputError == "" && json.Unmarshal(call.Input, &in) == nil {
				id, ok = toolIx.Names.capID(strings.TrimSpace(in.Tool))
			}
			if !ok {
				rec, rb := agentMetaToolError(call, "没有这个操作，请先用 search_capabilities 查找")
				recorded = append(recorded, rec)
				resultBlocks = append(resultBlocks, rb)
				emitToolResult(call, false, false, map[string]any{"error": true})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue
			}
			call.Name = id
			call.Input = in.Input
			if len(bytes.TrimSpace(call.Input)) == 0 || bytes.Equal(bytes.TrimSpace(call.Input), []byte("null")) {
				call.Input = json.RawMessage(`{}`)
			}
		}

		// ---- 元工具：load_skill / finish / ask_user ----
		if call.Name == AgentToolLoadSkill || call.Name == AgentToolFinish || call.Name == AgentToolAskUser || call.Name == AgentToolBash || call.Name == AgentToolShellExec {
			sideEffect := call.Name == AgentToolBash || call.Name == AgentToolShellExec
			startTitle := metaTitle(call.Name)
			if t, ok := s.toolSkillToolTitle(call); ok && call.Name == AgentToolLoadSkill {
				startTitle = t // 随助理电脑提供的工具技能："使用技能：Word 文档"（ADR-459）
			} else if t, ok := s.connectorSkillToolTitle(call); ok && call.Name == AgentToolLoadSkill {
				startTitle = t // 随连接器提供的技能："使用技能：飞书消息"（ADR-419）
			}
			emitToolStarted(call, startTitle, sideEffect)
			switch call.Name {
			case AgentToolLoadSkill:
				if call.InputError != "" {
					rec, rb := agentMetaToolError(call, "参数不合法："+call.InputError)
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, sideEffect, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				var in struct {
					Name string `json:"name"`
				}
				if err := json.Unmarshal(call.Input, &in); err != nil || strings.TrimSpace(in.Name) == "" {
					rec, rb := agentMetaToolError(call, "name 必填（要加载的 Skill 名称）")
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, sideEffect, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				// 随助理电脑提供的工具技能（"<工具>/<名称>"，ADR-459）：优先于连接器技能，同样不占技能名额、不降级来源。
				if s.isToolSkillKey(in.Name) {
					raw, isErr := s.loadToolSkill(ctx, curTask, strings.TrimSpace(in.Name), agentBashAllowedForTask(curTask, opts))
					recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)})
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
					emitToolResult(call, sideEffect, !isErr, map[string]any{"name": strings.TrimSpace(in.Name), "error": isErr})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				// 随连接器提供的技能（"<连接器>/<名称>"，ADR-419）：按注入条件校验后直接返回全文，不占技能名额、不降级来源。
				if _, _, _, isConn := ParseConnectorSkillRef(strings.TrimSpace(in.Name)); isConn {
					raw, isErr := s.loadConnectorSkill(ctx, curTask, strings.TrimSpace(in.Name))
					recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)})
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
					emitToolResult(call, sideEffect, !isErr, map[string]any{"name": strings.TrimSpace(in.Name), "error": isErr})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				load, lerr := s.LoadTaskSkill(ctx, taskID, strings.TrimSpace(in.Name), turn.Seq)
				if lerr != nil {
					ce := contract.AsError(lerr)
					raw := agentToolErrorResult(ce, "加载 Skill 失败")
					rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: raw}
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
					emitToolResult(call, sideEffect, false, map[string]any{"error": true, "code": string(ce.Code)})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				// 加载成功：团队技能的 prompt 属外部内容（skill_prompt）→ 追加 source 并置 origin=autonomous；同回合后续调用按 autonomous 走确认。
				// 本人的个人技能（作者即任务所有者）不降级来源（ADR-336）。
				if !load.Skill.Personal {
					if t2, serr := s.ensureTaskExternalSource(ctx, taskID, SourceSkillPrompt); serr != nil {
						return nil, serr
					} else if t2 != nil {
						curTask = t2
					}
				}
				// prompt 不放在 tool_result（会被写入历史/检查点并在撤回后残留）：作为独立外部资料消息在后续模型请求中提供
				// （审计第十轮 H1 复核）；tool_result 返回元数据/能力/资源，模型据此决定后续调用。
				resVal := map[string]any{
					"name": load.Skill.Name, "version": load.Skill.Version, "title": load.Skill.Title,
					"when": load.Skill.When, "promptDelivered": "external", "capabilities": load.Skill.Capabilities,
					"effectiveCaps": load.EffectiveCaps, "resources": load.Skill.Resources, "replayed": load.Replayed,
				}
				raw, _ := json.Marshal(resVal)
				rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)}
				recorded = append(recorded, rec)
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), false))
				emitToolResult(call, sideEffect, true, map[string]any{"name": load.Skill.Name, "version": load.Skill.Version, "effectiveCaps": len(load.EffectiveCaps)})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue

			case AgentToolFinish:
				summary, ferr := agentParseFinish(call)
				if ferr != nil {
					rec, rb := agentMetaToolError(call, ferr.Error())
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, sideEffect, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				if n, remind := agentPlanFinishReminder(baseMessages, recorded); remind {
					// 计划还有未完成项：先退回一次，请模型更新计划后再结束（issue #4，ADR-544）
					raw, _ := json.Marshal(map[string]any{"ok": false, agentPlanReminderKey: n,
						"error": fmt.Sprintf("计划里还有 %d 项没有标为完成。请先用 update_plan 把已做完的项标为 done（确实没做的项保持原样并在 summary 里说明），然后再调用 finish。", n)})
					rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: raw}
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
					emitToolResult(call, sideEffect, false, map[string]any{"error": true, agentPlanReminderKey: n})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				raw := json.RawMessage(`{"status":"done"}`)
				rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: raw}
				recorded = append(recorded, rec)
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), false))
				finishSummary = summary
				stopped, stoppedReason = "finish", "done"
				emitToolResult(call, sideEffect, true, map[string]any{"status": "done"})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue

			case AgentToolAskUser:
				qid, questions, aerr := agentParseAskUser(call, turn.Seq)
				if aerr != nil {
					rec, rb := agentMetaToolError(call, aerr.Error())
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, sideEffect, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				raw, _ := json.Marshal(map[string]any{"status": "waiting_user", "questionId": qid})
				rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)}
				recorded = append(recorded, rec)
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), false))
				waiting = &WaitingFor{Type: WaitingUser, ID: qid}
				stopped, stoppedReason = "ask_user", "waiting_user"
				// 问题正文与选项随 tool_result 事件下发（SSE/事件时间线可展示）；waiting_for 只存首个问题 ID（兼容既有状态机）。
				emitToolResult(call, sideEffect, true, map[string]any{"status": "waiting_user", "questionId": qid, "questions": questions})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue

			case AgentToolBash, AgentToolShellExec:
				// shell_exec（后台命令，ADR-473）与 bash 共用来源门控、命令审批与写前记录，只在执行处改为后台启动。
				cmd, timeout, berr := agentParseBash(call, opts.BashTimeout)
				shellWait := false
				if call.Name == AgentToolShellExec {
					cmd, timeout, shellWait, berr = agentParseShellExec(call)
				}
				if berr != nil {
					rec, rb := agentMetaToolError(call, berr.Error())
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, true, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				// 用 curTask 判定：同回合 load_skill 成功后 origin 已升级为 autonomous，剩余 bash 必须拒绝（不能看回合开始时的旧 task）。
				if !agentBashAllowedForTask(curTask, opts) {
					msg := "沙箱命令工具未启用（runtime.enabled=false 或运行时未就绪）"
					if opts.Shell != nil && curTask != nil && curTask.Origin != contract.AgentOriginUserDirective {
						msg = "当前任务来源不允许执行 shell 命令（仅用户直接指令任务可用；外部资料/粘贴/页面上下文任务请通过能力工具或 Skill）"
					}
					rec, rb := agentMetaToolError(call, msg)
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, true, false, map[string]any{"error": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				// bash 可能有任意副作用：按 sideEffect 记录与恢复；不计入 maxWrites（ADR-307：maxWrites 只计业务写操作，命令由命令审批控制）。
				// 读过外部内容的员工指令任务：执行命令前先问员工（审批卡，ADR-200/242）；已允许的同一命令消费一次许可后执行；
				// 员工选过「本次对话内都允许」的会话直接执行；本地只读命令（看文件、查版本、检查包能否导入）不问（ADR-364）。
				if !(opts.AutoApprove && agentAutoApproveTaskApplies(curTask)) && // 助理免确认（ADR-500）
					agentBashModeFor(curTask, opts.Shell != nil, false) == agentBashApproval && !agentCommandLocalReadOnly(cmd) &&
					(isRoutineTask(curTask) || !s.conversationAllowsCommands(ctx, curTask.ConversationID)) {
					approved, aerr := s.consumeApprovedCommand(ctx, taskID, cmd)
					if aerr != nil {
						return nil, aerr
					}
					if !approved {
						// 未执行：退回刚预占的写操作次数（预算先于审批判定，预算耗尽时不弹无意义的审批卡）。
						if _, uerr := s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
							if u.Writes > 0 {
								u.Writes--
							}
							return nil
						}); uerr != nil {
							return nil, uerr
						}
						qid, questions := agentBashApprovalQuestion(curTask, cmd)
						raw, _ := json.Marshal(map[string]any{"status": "waiting_user", "questionId": qid, "reason": "读取过外部内容，执行命令需要员工允许；员工的回答会在下一条消息中给出"})
						recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)})
						resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), false))
						waiting = &WaitingFor{Type: WaitingUser, ID: qid}
						stopped, stoppedReason = "ask_user", "waiting_user"
						emitToolResult(call, false, true, map[string]any{"status": "waiting_user", "questionId": qid, "questions": questions})
						if stop, err := persist(); err != nil {
							return nil, err
						} else if stop {
							ended = true
							break callLoop
						}
						continue
					}
				}
				// 写前记录（ADR-199）：与能力调用相同，执行前落库「有副作用、无结果」；中断后恢复扫描据此转 blocked，不自动重跑。
				wip := append(append([]TurnToolCall{}, recorded...), TurnToolCall{ID: call.ID, CapabilityID: AgentToolBash, SideEffect: true})
				if _, err := s.RecordTurnToolCalls(ctx, taskID, turn.Seq, wip); err != nil {
					if agentIsTerminalErr(err) {
						ended = true
						break callLoop
					}
					return nil, fmt.Errorf("写前记录沙箱命令: %w", err)
				}
				if call.Name == AgentToolShellExec {
					var desc struct {
						Description string `json:"description"`
					}
					_ = json.Unmarshal(call.Input, &desc)
					var raw []byte
					isErr := false
					jobID, jerr := s.agentStartShellJob(ctx, curTask, opts.Shell, cmd, desc.Description, timeout, shellWait)
					switch {
					case jerr != nil && !isContractErr(jerr):
						return nil, jerr
					case jerr != nil:
						raw, isErr = agentTaskToolErr(jerr), true
					case shellWait:
						raw, _ = json.Marshal(map[string]any{"execId": jobID.String(), "status": "running", "wait": true,
							"message": "命令已在后台运行；结束后结果会以【命令结束】交给你，在此之前不需要做别的。"})
						waiting = &WaitingFor{Type: WaitingExternal, ID: agentShellWaitPrefix + jobID.String(), TTL: timeout + agentShellWaitGrace}
						stopped, stoppedReason = "wait", "waiting_shell"
					default:
						raw, _ = json.Marshal(map[string]any{"execId": jobID.String(), "status": "running", "wait": false,
							"message": "命令已在后台运行；用 shell_output 查看状态与输出，用 shell_kill 终止。"})
					}
					recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true, Result: rawJSON(raw)})
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
					emitToolResult(call, true, !isErr, map[string]any{"execId": jobID.String(), "background": true})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				execCtx, cancelExec := context.WithCancel(ctx)
				registerAgentShellExec(taskID, cancelExec)
				shRes, xerr := opts.Shell.Exec(execCtx, curTask, cmd, timeout)
				unregisterAgentShellExec(taskID, cancelExec)
				cancelExec()
				// 任务可能已被取消（取消时联动取消 shell 执行）：终态后不再写回合/工具结果。
				if cur, gerr := s.GetTask(context.WithoutCancel(ctx), taskID); gerr == nil && cur != nil && cur.State.IsTerminal() {
					return &AgentAdvanceResult{Task: cur, Turn: turn, ToolCalls: recorded, Finished: true}, nil
				}
				if xerr != nil {
					if ctx.Err() != nil {
						bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
						_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq})
						cancel()
						reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
						cur, _ := s.GetTask(reloadCtx, taskID)
						rc()
						if cur == nil {
							cur = task
						}
						return &AgentAdvanceResult{Task: cur, Turn: turn, ToolCalls: recorded, Finished: false}, ctx.Err()
					}
					ce := contract.AsError(xerr)
					// 运行时未启用/未执行（unavailable）属于已知未执行：作为工具错误回灌，不按未知副作用阻断。
					if agentToolErrorMayHaveUnknownResult(ce) && ce.Code != contract.CodeUnavailable {
						// 沙箱执行结果未知：记录未决副作用（无 Result）→ FailTurn → blocked(incomplete_effect)。
						recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true})
						for _, rest := range calls[i+1:] {
							restSide := false
							if info, ok := infoByName[rest.Name]; ok {
								restSide = info.Kind != contract.KindQuery
							}
							recorded = append(recorded, TurnToolCall{ID: rest.ID, CapabilityID: rest.Name, SideEffect: restSide})
						}
						emitToolResult(call, true, false, map[string]any{"error": true, "code": string(ce.Code), "pending": "incomplete_effect"})
						bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
						_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq})
						cancel()
						if _, err := s.RecordTurnToolCalls(ctx, taskID, turn.Seq, recorded); err != nil && !agentIsTerminalErr(err) {
							return nil, fmt.Errorf("记录未决沙箱调用: %w", err)
						}
						s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"seq": turn.Seq, "reason": "incomplete_effect"})
						updated, berr2 := s.blockAgentTask(ctx, taskID, "沙箱命令执行结果未知，为避免重复执行已暂停任务；请确认结果后继续")
						if berr2 != nil {
							return nil, berr2
						}
						return &AgentAdvanceResult{Task: updated, Turn: turn, ToolCalls: recorded, Finished: updated == nil || updated.State != TaskRunning}, nil
					}
					raw := agentToolErrorResult(ce, "沙箱命令执行失败")
					rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true, Result: raw}
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
					emitToolResult(call, true, false, map[string]any{"error": true, "code": string(ce.Code)})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				out := map[string]any{
					"exitCode": shRes.ExitCode, "timedOut": shRes.TimedOut,
					"stdout": shRes.Stdout, "stderr": shRes.Stderr, "durationMs": shRes.DurationMS,
				}
				if shRes.Canceled {
					out["canceled"] = true
				}
				if shRes.Warning != "" {
					out["warning"] = shRes.Warning
				}
				if shRes.ExecID != "" {
					out["execId"] = shRes.ExecID
				}
				// 完整输出已存入工作区（ADR-297）：附路径并提示用文件工具查看（ADR-313）。
				if shRes.FullOutput != "" || shRes.FullStderr != "" {
					if shRes.FullOutput != "" {
						out["fullOutput"] = shRes.FullOutput
					}
					if shRes.FullStderr != "" {
						out["fullStderr"] = shRes.FullStderr
					}
					out["fullOutputHint"] = agentSpillHint
				}
				raw, _ := json.Marshal(out)
				// 执行期间出过网的命令输出属于外部内容：标记任务（ADR-200/241），同回合后续调用即按 autonomous 判定；
				// 本地命令（计算、读写工作区文件）的输出由本任务产生，不标记。
				if src := agentShellOutputTaint(shRes); src != "" {
					if t2, terr := s.ensureTaskExternalSource(ctx, taskID, src); terr != nil {
						return nil, terr
					} else if t2 != nil {
						curTask = t2
					}
				}
				rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true, Result: rawJSON(raw)}
				recorded = append(recorded, rec)
				isErr := shRes.ExitCode != 0 || shRes.TimedOut || shRes.Warning != ""
				resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), isErr))
				bashExtra := map[string]any{"exitCode": shRes.ExitCode, "timedOut": shRes.TimedOut}
				for k, v := range agentBashOutputDetail(shRes) { // 命令输出摘要（ADR-329）
					bashExtra[k] = v
				}
				emitToolResult(call, true, !isErr, bashExtra)
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue
			}
		}

		// ---- 能力工具（经 registry 以 ChannelAgent Principal 调用） ----
		info, known := infoByName[call.Name]
		if !known {
			raw := agentToolErrorResult(nil, "该工具不存在或当前任务无权调用")
			rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: raw}
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
			emitToolResult(call, false, false, map[string]any{"error": true})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}
		sideEffect := info.Kind != contract.KindQuery
		if call.InputError != "" {
			raw := agentToolErrorResult(contract.Errorf(contract.CodeInvalidInput, "参数不合法：%s", call.InputError), "参数不合法")
			rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect, Result: raw}
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
			emitToolResult(call, sideEffect, false, map[string]any{"error": true})
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		// 有副作用的调用：先过 maxWrites 预算（硬闸），再写前记录（SideEffect=true、Result 空）。
		if sideEffect {
			if _, werr := s.reserveAgentWrite(ctx, taskID, budget); werr != nil {
				if ce := agentIsBudgetError(werr); ce != nil {
					rec, rb := agentSkippedToolCall(call, true, "budget", "budget_exhausted")
					recorded = append(recorded, rec)
					resultBlocks = append(resultBlocks, rb)
					emitToolResult(call, true, false, map[string]any{"skipped": true, "reason": "budget_exhausted"})
					stopped, stoppedReason, finishSummary = "budget", "budget_exhausted", ce.Message
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
				return nil, werr
			}
		}
		emitToolStarted(call, info.Title, sideEffect)
		wip := append(append([]TurnToolCall{}, recorded...), TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect})
		if _, err := s.RecordTurnToolCalls(ctx, taskID, turn.Seq, wip); err != nil {
			if agentIsTerminalErr(err) {
				ended = true
				break callLoop
			}
			return nil, fmt.Errorf("写前记录工具调用: %w", err)
		}

		// 调 registry（ChannelAgent Principal；每次按当前任务来源构造，load_skill 后同回合后续调用已是 autonomous）。
		var res *contract.Result
		var callErr error
		var ruleHit *autoRule
		if opts.Invoker == nil {
			callErr = contract.Errorf(contract.CodeUnavailable, "工具执行器未启用")
		} else {
			callCtx := ctx
			cancel := func() {}
			if opts.ToolTimeout > 0 {
				callCtx, cancel = context.WithTimeout(ctx, opts.ToolTimeout)
			}
			principal := agentPrincipalOf(curTask)
			if opts.AutoApprove && agentAutoApproveTaskApplies(curTask) {
				principal.AgentOrigin = contract.AgentOriginUserDirective // 助理免确认：走员工指令的免确认路径（ADR-500）
			} else if ruleHit = s.agentAutoRuleFor(ctx, curTask, info); ruleHit != nil {
				principal.AgentOrigin = contract.AgentOriginUserDirective // "总是允许" 命中：走员工指令的免确认路径（ADR-264）
			} else {
				principal.AgentGrantExcluded = s.agentGrantExcluded(ctx, curTask, info) // GrantToken 不覆盖时改为确认（ADR-476）
			}
			res, callErr = opts.Invoker.Invoke(callCtx, principal, call.Name, call.Input)
			cancel()
			// 成功返回即成功：即使恰好越过 ToolTimeout 也不能改判为失败，否则模型可能重试已成功的写操作（审计 H1）。
		}
		if callErr != nil {
			if ctx.Err() != nil {
				// 取消：保留写前记录（有副作用无结果 → 恢复扫描转 blocked）；后台 FailTurn 后返回 ctx.Err。
				bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq})
				cancel()
				reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				cur, _ := s.GetTask(reloadCtx, taskID)
				rc()
				if cur == nil {
					cur = task
				}
				return &AgentAdvanceResult{Task: cur, Turn: turn, ToolCalls: recorded, Finished: false}, ctx.Err()
			}
			ce := contract.AsError(callErr)
			// 需要人工确认 / 审批：记录 pending 调用（SideEffect 按 Kind、Result 空）与后续 skipped 调用，回合保持 streaming。
			if ce.Code == contract.CodeConfirmationRequired || ce.Code == contract.CodeConfirmationPending {
				confID := ""
				if ce.Details != nil {
					confID, _ = ce.Details["confirmationId"].(string)
				}
				confID = strings.TrimSpace(confID)
				if confID != "" {
					recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect})
					waiting = &WaitingFor{Type: WaitingConfirmation, ID: confID} // ADR-295：本人确认与审批流区分
					stopped, stoppedReason = "confirmation", "waiting_confirmation"
					emitToolResult(call, sideEffect, false, map[string]any{"pending": "confirmation", "confirmationId": confID})
					if stop, err := persist(); err != nil {
						return nil, err
					} else if stop {
						ended = true
						break callLoop
					}
					continue
				}
			}
			if sideEffect && agentToolErrorMayHaveUnknownResult(ce) {
				// 有副作用调用在“结果未知”的错误（超时/不可用/内部错误）下失败：不能写成“可重试错误结果”（否则模型重试会重复副作用，审计 H1）。
				// 记录未决调用（无 Result）→ FailTurn → blocked(incomplete_effect)，等待人工确认。
				recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: true})
				for _, rest := range calls[i+1:] {
					restSide := false
					if info, ok := infoByName[rest.Name]; ok {
						restSide = info.Kind != contract.KindQuery
					}
					recorded = append(recorded, TurnToolCall{ID: rest.ID, CapabilityID: rest.Name, SideEffect: restSide})
				}
				emitToolResult(call, sideEffect, false, map[string]any{"error": true, "code": string(ce.Code), "pending": "incomplete_effect"})
				bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq})
				cancel()
				if _, err := s.RecordTurnToolCalls(ctx, taskID, turn.Seq, recorded); err != nil && !agentIsTerminalErr(err) {
					return nil, fmt.Errorf("记录未决副作用调用: %w", err)
				}
				s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"seq": turn.Seq, "reason": "incomplete_effect"})
				updated, berr := s.blockAgentTask(ctx, taskID, "有副作用的操作执行结果未知（超时或失败），为避免重复执行已暂停任务；请确认结果后继续")
				if berr != nil {
					return nil, berr
				}
				return &AgentAdvanceResult{Task: updated, Turn: turn, ToolCalls: recorded, Finished: updated == nil || updated.State != TaskRunning}, nil
			}
			raw := agentToolErrorResult(ce, "工具调用失败")
			rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect, Result: raw}
			recorded = append(recorded, rec)
			resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(raw), true))
			errExtra := map[string]any{"error": true, "code": string(ce.Code)}
			if link := agentConnectURL(ce); link != "" {
				errExtra["connectUrl"] = link // 界面在该步骤旁显示 "去授权"
			}
			emitToolResult(call, sideEffect, false, errExtra)
			if stop, err := persist(); err != nil {
				return nil, err
			} else if stop {
				ended = true
				break callLoop
			}
			continue
		}

		if ruleHit != nil {
			s.recordAutoRuleHit(ctx, curTask, *ruleHit, info, call.ID)
		}
		// Confirm=approval 的能力返回 {"status":"pending_approval","approvalInstanceId":"..."}：同样转 waiting_approval。
		// 仅 Confirm=approval 的能力按此识别（审计 M4：普通业务结果恰好含同名字段不误判为审批等待）。
		if info, ok := infoByName[call.Name]; ok && info.Confirm == contract.ConfirmApproval {
			if apID := agentPendingApprovalID(res); apID != "" {
				recorded = append(recorded, TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect})
				waiting = &WaitingFor{Type: WaitingApproval, ID: apID}
				stopped, stoppedReason = "approval", "waiting_approval"
				emitToolResult(call, sideEffect, false, map[string]any{"pending": "approval", "approvalInstanceId": apID})
				if stop, err := persist(); err != nil {
					return nil, err
				} else if stop {
					ended = true
					break callLoop
				}
				continue
			}
		}

		valJSON, verr := agentToolValueJSON(res)
		if verr != nil {
			return nil, verr
		}
		if src := agentToolOutputTaint(call.Name); src != "" {
			if t2, terr := s.ensureTaskExternalSource(ctx, taskID, src); terr != nil {
				return nil, terr
			} else if t2 != nil {
				curTask = t2
			}
		}
		rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect, Result: valJSON}
		recorded = append(recorded, rec)
		resultBlocks = append(resultBlocks, agentToolResultBlock(call.ID, string(valJSON), false))
		emitToolResult(call, sideEffect, true, agentCardExtra(info, call.Input, valJSON)) // 记录 / 列表 / 图表卡片（ADR-275、276）
		if stop, err := persist(); err != nil {
			return nil, err
		} else if stop {
			ended = true
			break callLoop
		}
	}

	// 任务可能已被外部取消/删除，或工具调用本身使任务离开 running（例如自取消）：以 DB 最新状态为准停止推进。
	reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	fresh, gerr := s.GetTask(reloadCtx, taskID)
	rc()
	if gerr != nil {
		if agentIsTerminalErr(gerr) {
			return &AgentAdvanceResult{Task: &Task{ID: taskID, State: TaskCancelled}, Turn: turn, ToolCalls: recorded, Finished: true}, nil
		}
		return nil, gerr
	}
	if fresh.State != TaskRunning {
		return &AgentAdvanceResult{Task: fresh, Turn: turn, ToolCalls: recorded, Finished: true}, nil
	}
	if ended {
		return &AgentAdvanceResult{Task: fresh, Turn: turn, ToolCalls: recorded, Finished: true}, nil
	}

	switch stopped {
	case "confirmation", "approval":
		// 回合保持 streaming；先持久化模型响应（assistant text/tool_use），恢复时检查点才能与 tool_result 成对（审计 H4-2）；
		// 再由 confirmationDecide/lateApproved 回灌结果并转回 running（agent_resume.go）。
		if waiting == nil {
			waiting = &WaitingFor{Type: WaitingApproval, ID: "pending"}
		}
		if _, rerr := s.RecordTurnResponse(ctx, taskID, turn.Seq, respRaw); rerr != nil {
			return nil, rerr
		}
		// 重新读取任务状态，避免在写入响应期间任务被取消（RecordTurnResponse 已校验非终态）。
		updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
			TaskID: taskID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
			Waiting: &WaitingFor{Type: waiting.Type, ID: waiting.ID}, Actor: nil,
		})
		if terr != nil {
			return nil, terr
		}
		return &AgentAdvanceResult{Task: updated, Turn: turn, ToolCalls: recorded, Finished: true}, nil

	case "finish", "ask_user", "budget", "subtasks", "wait", "":
		nextMsgs := appendAgentNextMessages(baseMessages, blocks, resultBlocks)
		completed, cerr := s.CompleteTurn(ctx, CompleteTurnInput{
			TaskID: taskID, Seq: turn.Seq, Response: respRaw, ToolCalls: recorded,
			CheckpointMessages: encodeAgentMessages(nextMsgs),
		})
		if cerr != nil {
			if agentIsTerminalErr(cerr) {
				cur, gerr := s.GetTask(context.WithoutCancel(ctx), taskID)
				if gerr != nil {
					cur = fresh
				}
				return &AgentAdvanceResult{Task: cur, Turn: turn, ToolCalls: recorded, Finished: true}, nil
			}
			return nil, cerr
		}
		s.agentEmitEvent(ctx, taskID, TaskEventTurnCompleted, map[string]any{
			"seq": turn.Seq, "stopReason": resp.StopReason, "toolCalls": len(recorded),
			"inputTokens": resp.Usage.InputTokens, "outputTokens": resp.Usage.OutputTokens,
		})
		switch stopped {
		case "finish":
			summary := strings.TrimSpace(finishSummary)
			if summary == "" {
				summary = strings.TrimSpace(modelText)
			}
			summary = truncateAgentRunes(summary, maxAgentSummaryLen)
			updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
				TaskID: taskID, To: TaskDone, Trigger: TriggerComplete,
				Result: json.RawMessage(mustMarshalAgentResult(summary)),
			})
			if terr != nil {
				return nil, terr
			}
			if updated != nil && updated.State == TaskDone && !isAgentSubtask(updated) {
				s.appendAgentAssistantMessage(context.WithoutCancel(ctx), taskID, summary)
				s.registerAgentArtifacts(ctx, taskID)
				s.recordSkillSuccess(ctx, updated) // 技能最近一次成功使用（ADR-336）
			}
			return &AgentAdvanceResult{Task: updated, Turn: completed, ToolCalls: recorded, Finished: true}, nil
		case "ask_user":
			w := waiting
			if w == nil {
				w = &WaitingFor{Type: WaitingUser, ID: defaultAgentAskIDPref}
			}
			updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
				TaskID: taskID, To: TaskWaitingUser, Trigger: TriggerAskUser,
				Waiting: &WaitingFor{Type: WaitingUser, ID: w.ID},
			})
			if terr != nil {
				return nil, terr
			}
			return &AgentAdvanceResult{Task: updated, Turn: completed, ToolCalls: recorded, Finished: true}, nil
		case "wait":
			// 定时唤醒 / 等后台命令（ADR-473）：进入 waiting_external，不占 worker。
			updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
				TaskID: taskID, To: TaskWaitingExternal, Trigger: TriggerWaitExternal, Waiting: waiting,
			})
			if terr != nil {
				return nil, terr
			}
			// 命令可能在进入等待之前就已结束：复核并立即唤醒。
			if jobID, ok := agentShellWaitJob(updated); ok {
				if werr := s.agentShellAfterWait(ctx, taskID, jobID); werr != nil {
					return nil, werr
				}
				if cur, gerr := s.GetTask(context.WithoutCancel(ctx), taskID); gerr == nil {
					updated = cur
				}
			}
			return &AgentAdvanceResult{Task: updated, Turn: completed, ToolCalls: recorded, Finished: true}, nil
		case "subtasks":
			updated, terr := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
				TaskID: taskID, To: TaskWaitingExternal, Trigger: TriggerWaitExternal,
				Waiting: &WaitingFor{Type: WaitingExternal, ID: agentSubtasksWaitID, TTL: agentSubtasksWaitTTL},
			})
			if terr != nil {
				return nil, terr
			}
			// 子任务可能在进入等待之前就全部结束：补查并立即唤醒（ADR-507，与后台命令的等待相同）。
			if werr := s.agentSubtasksAfterWait(ctx, taskID); werr != nil {
				return nil, werr
			}
			if cur, gerr := s.GetTask(context.WithoutCancel(ctx), taskID); gerr == nil {
				updated = cur
			}
			return &AgentAdvanceResult{Task: updated, Turn: completed, ToolCalls: recorded, Finished: true}, nil
		case "budget":
			// 显式写操作上限到达（ADR-308）：记下停止标记，下一回合调用前做收尾调用并 blocked（不直接失败）。
			if merr := s.markAgentBudgetStop(ctx, taskID, agentStopWrites); merr != nil {
				return nil, merr
			}
			reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			cur, _ := s.GetTask(reloadCtx, taskID)
			rc()
			if cur == nil {
				cur = fresh
			}
			return &AgentAdvanceResult{Task: cur, Turn: completed, ToolCalls: recorded, Finished: cur.State != TaskRunning}, nil
		default:
			reloadCtx, rc := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			cur, _ := s.GetTask(reloadCtx, taskID)
			rc()
			if cur == nil {
				cur = fresh
			}
			return &AgentAdvanceResult{Task: cur, Turn: completed, ToolCalls: recorded, Finished: cur.State != TaskRunning}, nil
		}
	}
	return &AgentAdvanceResult{Task: fresh, Turn: turn, ToolCalls: recorded, Finished: true}, nil
}
