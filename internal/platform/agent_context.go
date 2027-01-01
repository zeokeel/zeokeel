package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 上下文两层管理（第 20.3.7 节，ADR-309）：不限次数后长任务会超出模型窗口。
//   - 第一层（不调用模型）：较早的大工具结果换成占位说明，保留调用本身（参考 Anthropic context editing 的 clear_tool_uses）；
//   - 第二层（调用模型，计量计费）：仍超过阈值时把较早的消息摘要成一条【之前进展摘要】，保留最近回合。
// 两层都只在越过阈值时一次做到位，并随检查点持久化，之后各回合的提示前缀保持稳定（利于提示缓存命中）。

const (
	// agentClearedToolResult 是被清理的旧工具结果占位。
	agentClearedToolResult = "（较早的工具结果已省略以节省篇幅；需要时可以重新读取或重新查询）"

	agentContextThresholdPct = 70 // 估算请求 token 超过窗口的 70% 时处理
	agentContextKeepPct      = 30 // 摘要压缩后保留的最近回合约占窗口的 30%
	agentClearKeepRecent     = 3  // 第一层保留最近 3 条工具结果消息
	agentClearMinChars       = 1000
	agentCompactMaxTokens    = 2000
	agentCompactBlockRunes   = 2000

	// TaskEventContextCompacted 记录一次上下文管理（layer=clear|compact）。
	TaskEventContextCompacted = "context_compacted"

	agentCompactSystem = "你负责为进行中的工作任务写一份可独立接续的交接摘要，供另一个看不到旧消息的助理接着完成。请用中文、条目式，务必包含：" +
		"1) 员工的原始请求与所有约束/验收标准（保留关键数字、文件名、格式、范围和数量要求）；" +
		"2) 已完成且已验证的结果（逐项写清文件路径、关键值、是否已检查通过）；" +
		"3) 关键事实与决策（读取到的关键数据、字段/工作表/幻灯片定位、配置与参数、工具返回的重要结论）；" +
		"4) 已尝试但失败的方法或错误（避免重复同样的调用、命令或猜测，并注明正确用法或下一步）；" +
		"5) 尚未完成的具体事项与下一步（不要声称未验证的工作已完成）。不要编造，不要写客套话，不超过 1500 字。"
)

func agentContextOver(est, window int64) bool {
	return window > 0 && est*100 > window*agentContextThresholdPct
}

// agentClearOldToolResults 把最近 keepRecent 条工具结果消息之外、超过 minChars 字符的工具结果替换为占位（不修改入参）。
func agentClearOldToolResults(msgs []AgentMessage, keepRecent, minChars int) ([]AgentMessage, int) {
	resultIdx := []int{}
	for i, m := range msgs {
		if m.Role != AgentRoleUser {
			continue
		}
		for _, b := range m.Content {
			if b.Type == AgentBlockToolResult {
				resultIdx = append(resultIdx, i)
				break
			}
		}
	}
	if len(resultIdx) <= keepRecent {
		return msgs, 0
	}
	out := append([]AgentMessage(nil), msgs...)
	cleared := 0
	for _, i := range resultIdx[:len(resultIdx)-keepRecent] {
		var blocks []AgentContentBlock
		for j, b := range out[i].Content {
			if b.Type != AgentBlockToolResult || b.Content == agentClearedToolResult || len([]rune(b.Content)) <= minChars {
				continue
			}
			if blocks == nil {
				blocks = append([]AgentContentBlock(nil), out[i].Content...)
			}
			blocks[j].Content = agentClearedToolResult
			cleared++
		}
		if blocks != nil {
			out[i] = AgentMessage{Role: out[i].Role, Content: blocks}
		}
	}
	return out, cleared
}

func agentMessagesTokens(msgs []AgentMessage) int64 {
	return agentEstimatePromptTokens("", msgs, nil) - 64 - 1
}

// agentCompactSplit 选择摘要压缩的切分点：msgs[split:] 保留（从助理消息开始、约 keepTokens 以内，至少保留最后一条助理消息起的部分），
// msgs[:split] 交给模型摘要。无法压缩（消息太少）时返回 0。
func agentCompactSplit(msgs []AgentMessage, keepTokens int64) int {
	if len(msgs) < 4 {
		return 0
	}
	split := 0
	for i := len(msgs) - 1; i >= 2; i-- {
		if msgs[i].Role != AgentRoleAssistant {
			continue
		}
		if split != 0 && agentMessagesTokens(msgs[i:]) > keepTokens {
			break
		}
		split = i
	}
	if split < 2 {
		return 0
	}
	return split
}

// agentCompactedMessages 构造压缩后的消息：【之前进展摘要】（含员工原始请求）+ 保留的最近回合。
func agentCompactedMessages(goal, summary string, kept []AgentMessage) []AgentMessage {
	text := "【之前进展摘要】（较早的对话已压缩，以下是摘要；最近的步骤保留原文）\n员工最初的请求：" + strings.TrimSpace(goal) +
		"\n\n" + strings.TrimSpace(summary)
	out := []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: text}}}}
	return append(out, kept...)
}

// agentCompactTranscriptMaxRunes 返回待摘要转录的最大字符数：留出摘要输出（agentCompactMaxTokens）与系统提示后，
// 转录本身不超过窗口的约 30%；中文约 1 token/字，避免旧实现 window*2 字符把摘要请求本身撑出窗口。
func agentCompactTranscriptMaxRunes(window int64) int {
	if window <= 0 {
		return 4000
	}
	n := int(window * 30 / 100)
	if n < 2000 {
		return 2000
	}
	return n
}

// agentCompactTranscript 把待摘要的消息渲染为文字（每块截断，避免摘要请求本身超窗口）。
func agentCompactTranscript(msgs []AgentMessage, maxRunes int) string {
	var b strings.Builder
	for _, m := range msgs {
		role := "员工"
		if m.Role == AgentRoleAssistant {
			role = "助理"
		}
		for _, c := range m.Content {
			switch c.Type {
			case AgentBlockText:
				if strings.TrimSpace(c.Text) != "" {
					b.WriteString(role + "：" + truncateAgentRunes(c.Text, agentCompactBlockRunes) + "\n")
				}
			case AgentBlockToolUse:
				b.WriteString("助理调用工具 " + c.Name + "：" + truncateAgentRunes(string(c.Input), 500) + "\n")
			case AgentBlockToolResult:
				if c.Content == agentClearedToolResult {
					continue
				}
				tag := "工具结果"
				if c.IsError {
					tag = "工具错误"
				}
				b.WriteString(tag + "：" + truncateAgentRunes(c.Content, agentCompactBlockRunes) + "\n")
			}
		}
		if len([]rune(b.String())) > maxRunes {
			break
		}
	}
	return truncateAgentRunes(b.String(), maxRunes)
}

// agentManageContext 在越过阈值时执行两层上下文管理。返回处理后的 baseMessages；compacted=true 表示本次推进已用一个回合
// 做了摘要压缩（检查点已写），调用方应结束本次推进、下一次推进从新检查点开始。
func (s *Service) agentManageContext(ctx context.Context, task *Task, opts AgentRuntimeOptions, limits agentTaskLimits,
	system string, toolDefs []AgentToolDef, base []AgentMessage) ([]AgentMessage, bool, error) {
	window := agentContextWindow(ctx, opts.Model, task, limits)
	if !agentContextOver(agentEstimatePromptTokens(system, base, toolDefs), window) {
		return base, false, nil
	}
	cleared, n := agentClearOldToolResults(base, agentClearKeepRecent, agentClearMinChars)
	if n > 0 {
		s.agentEmitEvent(ctx, task.ID, TaskEventContextCompacted, map[string]any{"layer": "clear", "clearedResults": n})
	}
	if !agentContextOver(agentEstimatePromptTokens(system, cleared, toolDefs), window) {
		return cleared, false, nil
	}
	split := agentCompactSplit(cleared, window*agentContextKeepPct/100)
	if split == 0 {
		return cleared, false, nil
	}
	if err := s.agentCompactTurn(ctx, task, opts, cleared, split, window, "threshold"); err != nil {
		return nil, false, err
	}
	return nil, true, nil
}

// AgentContextModel 是 AgentModel 的可选扩展：本次用途选用的模型的上下文长度（token；cmd：以 AI 模型页的"上下文长度"为准，ADR-465）。
// 返回 0 表示未知，沿用全局设置 assistant.context_window。
type AgentContextModel interface {
	ContextWindow(ctx context.Context, purpose string) int
}

// agentContextWindow 返回本次推进使用的上下文长度：模型自报的优先，否则用任务限额里的全局值。
func agentContextWindow(ctx context.Context, m AgentModel, task *Task, limits agentTaskLimits) int64 {
	if cm, ok := m.(AgentContextModel); ok {
		if n := cm.ContextWindow(ctx, agentModelPurpose(task)); n > 0 {
			return int64(n)
		}
	}
	return limits.ContextWindow
}

// agentRecoverContextOverflow 处理模型返回的"上下文超长"（ADR-465）：本回合记 failed，先清理旧工具结果，再把较早的消息摘要压缩
// （保留的最近回合不超过当前估算的一半），写检查点后由下一次推进继续。消息太少已无法压缩时任务失败并提示调小上下文长度，不反复重试。
func (s *Service) agentRecoverContextOverflow(ctx context.Context, task *Task, turn *TurnRecord, opts AgentRuntimeOptions,
	window int64, base []AgentMessage) (*AgentAdvanceResult, error) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, ferr := s.FailTurn(bg, FailTurnInput{TaskID: task.ID, Seq: turn.Seq, Response: json.RawMessage(`{"error":"对话内容超过模型上下文长度"}`)})
	cancel()
	if ferr != nil && !agentIsTerminalErr(ferr) {
		return nil, ferr
	}
	cleared, _ := agentClearOldToolResults(base, agentClearKeepRecent, agentClearMinChars)
	split := agentCompactSplit(cleared, agentMessagesTokens(cleared)/2)
	if split == 0 {
		updated, terr := s.failAgentTask(ctx, task.ID, ReasonModelError,
			"对话内容超过了模型能处理的长度，已无法再压缩。请让管理员在「AI 模型」页把该模型的“上下文长度”调小，或把任务拆小后重试")
		if terr != nil {
			return nil, terr
		}
		return &AgentAdvanceResult{Task: updated, Turn: turn, Finished: updated == nil || updated.State != TaskRunning}, nil
	}
	if err := s.agentCompactTurn(ctx, task, opts, cleared, split, window, "overflow"); err != nil {
		return nil, err
	}
	cur, gerr := s.GetTask(ctx, task.ID)
	if gerr != nil {
		return nil, gerr
	}
	return &AgentAdvanceResult{Task: cur, Turn: turn, Finished: cur.State != TaskRunning}, nil
}

// agentCompactTurn 调用模型摘要较早的消息，作为一个独立回合写检查点（摘要失败时退回机械截断，不让任务失败）。
func (s *Service) agentCompactTurn(ctx context.Context, task *Task, opts AgentRuntimeOptions, msgs []AgentMessage, split int, window int64, trigger string) error {
	transcript := agentCompactTranscript(msgs[:split], agentCompactTranscriptMaxRunes(window))
	req := AgentModelRequest{System: agentCompactSystem, MaxTokens: agentCompactMaxTokens,
		Messages: []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: "请为以下任务进展写摘要：\n\n" + transcript}}}}}
	turn, err := s.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: encodeAgentTurnRequest(req, task.ToolsVersion)})
	if err != nil {
		return err
	}
	summary := ""
	resp, merr := s.agentMeteredCall(ctx, task, opts, &req)
	if merr == nil && resp != nil {
		for _, b := range resp.Content {
			if b.Type == AgentBlockText {
				summary += b.Text
			}
		}
	}
	mode := "model"
	if strings.TrimSpace(summary) == "" {
		mode = "fallback"
		if s.d.Logger != nil && merr != nil {
			s.d.Logger.WarnContext(ctx, "上下文摘要失败，退回机械截断", "taskId", task.ID.String(), "err", merr)
		}
		summary = "（较早的步骤因篇幅已省略，摘要暂不可用；请根据最近的步骤继续，需要时重新读取资料。）"
	}
	next := agentCompactedMessages(task.Goal, summary, msgs[split:])
	respRaw, _ := json.Marshal(AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: summary}}, StopReason: "end_turn"})
	if resp != nil {
		respRaw, _ = json.Marshal(AgentModelResponse{Content: resp.Content, StopReason: resp.StopReason, Usage: resp.Usage})
	}
	if _, err := s.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: turn.Seq, Response: respRaw, ToolCalls: []TurnToolCall{},
		CheckpointMessages: encodeAgentMessages(next)}); err != nil {
		return fmt.Errorf("写入压缩后的检查点: %w", err)
	}
	s.agentEmitEvent(ctx, task.ID, TaskEventContextCompacted, map[string]any{
		"layer": "compact", "trigger": trigger, "seq": turn.Seq, "mode": mode, "summarizedMessages": split, "keptMessages": len(msgs) - split,
	})
	return nil
}

// agentAppendUserNote 在消息末尾追加一段运行时提示：末尾是员工消息（含工具结果）时合并为同一条，否则新增一条员工消息。
func agentAppendUserNote(msgs []AgentMessage, note string) []AgentMessage {
	out := append([]AgentMessage(nil), msgs...)
	block := AgentContentBlock{Type: AgentBlockText, Text: note}
	if n := len(out); n > 0 && out[n-1].Role == AgentRoleUser {
		out[n-1] = AgentMessage{Role: AgentRoleUser, Content: append(append([]AgentContentBlock(nil), out[n-1].Content...), block)}
		return out
	}
	return append(out, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{block}})
}
