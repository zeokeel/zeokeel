package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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

	agentCompactSystem = "你负责为一个进行中的工作任务写进展摘要，供助理接着完成任务。请用中文、条目式写出：员工的原始请求；已完成的操作与结果；" +
		"已读到的关键数据（文件名、数字、结论）；遇到的问题；还没完成的部分。不要编造，不要写客套话，不超过 1500 字。"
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
	window := limits.ContextWindow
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
	if err := s.agentCompactTurn(ctx, task, opts, cleared, split, window); err != nil {
		return nil, false, err
	}
	return nil, true, nil
}

// agentCompactTurn 调用模型摘要较早的消息，作为一个独立回合写检查点（摘要失败时退回机械截断，不让任务失败）。
func (s *Service) agentCompactTurn(ctx context.Context, task *Task, opts AgentRuntimeOptions, msgs []AgentMessage, split int, window int64) error {
	transcript := agentCompactTranscript(msgs[:split], int(window*2)) // 约窗口一半的 token（按 4 字节 / token、中文 3 字节粗估）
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
		"layer": "compact", "seq": turn.Seq, "mode": mode, "summarizedMessages": split, "keptMessages": len(msgs) - split,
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
