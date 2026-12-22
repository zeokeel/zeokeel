package platform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 模型响应规范化与工具调用辅助 ----

type agentToolCall struct {
	ID string
	// Name 是能力 ID 或元工具名（resolveAgentToolCalls 已把模型工具名还原）；ToolName 是模型返回的原始工具名。
	Name         string
	ToolName     string
	Input        json.RawMessage
	InvalidInput string
	InputError   string
}

func normalizeAgentModelResponse(resp *AgentModelResponse, turnSeq int) (blocks []AgentContentBlock, calls []agentToolCall, text string) {
	if resp == nil {
		return nil, nil, ""
	}
	var sb strings.Builder
	for i, b := range resp.Content {
		switch b.Type {
		case AgentBlockText:
			if b.Text == "" {
				continue
			}
			tb := AgentContentBlock{Type: AgentBlockText, Text: b.Text}
			if len(b.Citations) > 0 && json.Valid(b.Citations) {
				tb.Citations = b.Citations
			}
			blocks = append(blocks, tb)
			sb.WriteString(b.Text)
		case AgentBlockServerTool: // 模型自带搜索的服务端工具块：原样保留回传，不执行（ADR-477）
			if len(b.Raw) > 0 && json.Valid(b.Raw) {
				blocks = append(blocks, AgentContentBlock{Type: AgentBlockServerTool, Raw: b.Raw})
			}
		case AgentBlockToolUse:
			call := agentToolCall{ID: b.ID, Name: strings.TrimSpace(b.Name), Input: b.Input, InvalidInput: b.InvalidInput, InputError: b.InputError}
			if call.ID == "" {
				call.ID = fmt.Sprintf("call_%d_%d", turnSeq, i)
			}
			if len(bytes.TrimSpace(call.Input)) == 0 {
				call.Input = json.RawMessage(`{}`)
			}
			if call.InvalidInput == "" && call.InputError == "" && !json.Valid(call.Input) {
				call.InputError = "参数不是合法 JSON"
			}
			if call.InputError != "" {
				call.Input = json.RawMessage(`{}`)
			}
			blocks = append(blocks, AgentContentBlock{Type: AgentBlockToolUse, ID: call.ID, Name: call.Name, Input: call.Input})
			calls = append(calls, call)
		}
	}
	return blocks, calls, sb.String()
}

// resolveAgentToolCalls 把模型返回的工具名还原为能力 ID（元工具与未知名称保持原样，由分发按「工具不存在」处理）。
func resolveAgentToolCalls(calls []agentToolCall, names *agentToolNameMap) []agentToolCall {
	for i := range calls {
		calls[i].ToolName = calls[i].Name
		if isAgentMetaTool(calls[i].Name) || names == nil {
			continue
		}
		if id, ok := names.capID(calls[i].Name); ok {
			calls[i].Name = id
		}
	}
	return calls
}

func agentToolResultBlock(callID, content string, isError bool) AgentContentBlock {
	return AgentContentBlock{Type: AgentBlockToolResult, ToolUseID: callID, Content: content, IsError: isError}
}

func agentToolErrorResult(ce *contract.Error, fallback string) json.RawMessage {
	code, msg := "", fallback
	if ce != nil {
		code = string(ce.Code)
		switch ce.Code {
		case contract.CodeValidationFailed, contract.CodeInvalidInput, contract.CodeConflict, contract.CodeRuleViolated, contract.CodeRecordLocked:
			msg = ce.Message // 校验/冲突信息有助于模型修正参数（不直接面向终端用户）
		case contract.CodeNotFound:
			msg = "该工具或数据不存在，或当前任务无权访问"
		case contract.CodeForbidden:
			msg = "没有权限执行该操作"
		case contract.CodeInsufficientScope:
			msg = "当前授权范围不足，无法执行该操作"
		case contract.CodeRateLimited:
			msg = "调用过于频繁，请稍后重试"
		case contract.CodeUnavailable:
			msg = "服务暂时不可用，请稍后重试"
		case contract.CodeBudgetExceeded:
			msg = "预算不足，无法执行该操作"
		case contract.CodeConfirmationUnavailable:
			msg = "该操作需要人工确认，但当前无法完成确认"
		default:
			if ce.Message != "" && len([]rune(ce.Message)) <= 200 {
				msg = ce.Message
			}
		}
	}
	if msg == "" {
		msg = "工具调用失败"
	}
	out := map[string]any{"code": code, "message": msg}
	// 外部服务尚未授权：保留原因与 "去授权" 直达地址，助理在回答中把链接给员工（ADR-236）
	if link := agentConnectURL(ce); link != "" {
		out["message"] = ce.Message
		out["connectUrl"] = link
		out["hint"] = "这是员工本人尚未授权外部服务，不是权限不足；请在回答中告诉用户先完成授权，并给出链接：" + link
	}
	b, _ := json.Marshal(map[string]any{"error": out})
	return b
}

func agentSkippedToolCall(call agentToolCall, sideEffect bool, stopped string, reason string) (TurnToolCall, AgentContentBlock) {
	raw, _ := json.Marshal(map[string]any{"status": "skipped", "reason": reason})
	rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: sideEffect, Result: raw}
	return rec, agentToolResultBlock(call.ID, string(raw), false)
}

func agentToolValueJSON(res *contract.Result) (json.RawMessage, error) {
	if res == nil {
		return json.RawMessage(`{}`), nil
	}
	if res.Value != nil {
		b, err := json.Marshal(res.Value)
		if err != nil {
			return nil, fmt.Errorf("编码工具结果: %w", err)
		}
		return rawJSON(b), nil
	}
	if res.Text != "" {
		b, _ := json.Marshal(map[string]any{"text": res.Text})
		return b, nil
	}
	return json.RawMessage(`{}`), nil
}

// agentPendingApprovalID 检查能力调用结果是否为审批待处理（Confirm=approval 的能力返回 {"status":"pending_approval","approvalInstanceId":"..."}）。
func agentPendingApprovalID(res *contract.Result) string {
	if res == nil || res.Value == nil {
		return ""
	}
	m, ok := res.Value.(map[string]any)
	if !ok {
		return ""
	}
	status, _ := m["status"].(string)
	if status != "pending_approval" {
		return ""
	}
	id, _ := m["approvalInstanceId"].(string)
	return strings.TrimSpace(id)
}

// agentEstimatePromptTokens 粗估本次模型输入的 prompt token（按 4 字节/token + 每消息 8 token 开销），
// 仅用于每日 token 配额预占；实际用量以响应 usage 结算。
func agentEstimatePromptTokens(system string, messages []AgentMessage, toolDefs []AgentToolDef) int64 {
	n := int64(len(system)+3)/4 + 64
	if tb, err := json.Marshal(toolDefs); err == nil {
		n += int64(len(tb)+3) / 4
	}
	for _, m := range messages {
		n += 8
		for _, b := range m.Content {
			n += int64(len(b.Text)+len(b.Content)+len(b.Input)+len(b.Name)+3) / 4
			for _, img := range b.Images { // 图片按尺寸估算（ADR-432）
				n += agentImageTokens(img)
			}
		}
	}
	return n
}

// agentBashAllowedForTask 报告该任务是否允许使用 bash 元工具（审计：仅用户直接指令任务；autonomous/外部来源任务默认禁用，
// 避免 Skill prompt/页面上下文/粘贴内容注入后无确认执行任意 shell；沙箱本身是第二道防线）。
func agentBashAllowedForTask(task *Task, opts AgentRuntimeOptions) bool {
	if isAgentSubtask(task) { // 子任务只读，不执行命令（ADR-469）
		return false
	}
	if opts.Shell != nil && opts.AutoApprove && agentAutoApproveTaskApplies(task) { // 助理免确认（ADR-500）
		return true
	}
	return agentBashModeFor(task, opts.Shell != nil, false) != agentBashDenied
}

// agentMetaToolError 构造元工具的参数错误结果（不执行能力；作为 tool_result 回灌模型）。
func agentMetaToolError(call agentToolCall, msg string) (TurnToolCall, AgentContentBlock) {
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": string(contract.CodeValidationFailed), "message": msg}})
	rec := TurnToolCall{ID: call.ID, CapabilityID: call.Name, SideEffect: false, Result: rawJSON(raw)}
	return rec, agentToolResultBlock(call.ID, string(raw), true)
}

func agentParseFinish(call agentToolCall) (string, error) {
	var in struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return "", fmt.Errorf("参数不是合法 JSON 对象")
	}
	summary := strings.TrimSpace(in.Summary)
	if len([]rune(summary)) > maxAgentSummaryLen {
		return "", fmt.Errorf("summary 不得超过 %d 个字符", maxAgentSummaryLen)
	}
	return summary, nil
}

// agentParseBash 解析 bash 元工具参数并规范化超时（默认 opts.BashTimeout 或 120s；单次 1s–600s）。
func agentParseBash(call agentToolCall, defTimeout time.Duration) (string, time.Duration, error) {
	var in struct {
		Command   string `json:"command"`
		TimeoutMS int64  `json:"timeoutMs"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return "", 0, fmt.Errorf("参数不是合法 JSON 对象")
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		return "", 0, fmt.Errorf("command 不能为空")
	}
	if len([]rune(cmd)) > 8000 {
		return "", 0, fmt.Errorf("command 不得超过 8000 个字符")
	}
	if defTimeout <= 0 {
		defTimeout = 120 * time.Second
	}
	timeout := defTimeout
	if in.TimeoutMS > 0 {
		if in.TimeoutMS < 1000 || in.TimeoutMS > 600000 {
			return "", 0, fmt.Errorf("timeoutMs 必须在 1000–600000 之间")
		}
		timeout = time.Duration(in.TimeoutMS) * time.Millisecond
	}
	return cmd, timeout, nil
}

func agentParseAskUser(call agentToolCall, turnSeq int) (string, []map[string]any, error) {
	var in struct {
		Questions []struct {
			ID       string   `json:"id"`
			Text     string   `json:"text"`
			Options  []string `json:"options"`
			Multiple bool     `json:"multiple"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return "", nil, fmt.Errorf("参数不是合法 JSON 对象")
	}
	if len(in.Questions) < 1 || len(in.Questions) > maxAgentAskQuestions {
		return "", nil, fmt.Errorf("questions 必须包含 1–%d 个问题", maxAgentAskQuestions)
	}
	first := ""
	seen := map[string]bool{}
	questions := make([]map[string]any, 0, len(in.Questions))
	for i, q := range in.Questions {
		id := strings.TrimSpace(q.ID)
		if id == "" {
			return "", nil, fmt.Errorf("questions[%d].id 不能为空", i)
		}
		// 与 waiting_for.id 上限 200 对齐：非法 ID 在回合完成/检查点之前就回灌为参数错误（审计 M3）。
		if len([]rune(id)) > maxAgentAskIDLen {
			return "", nil, fmt.Errorf("questions[%d].id 不得超过 %d 个字符", i, maxAgentAskIDLen)
		}
		if seen[id] {
			return "", nil, fmt.Errorf("questions[%d].id 重复（%s）", i, id)
		}
		seen[id] = true
		text := strings.TrimSpace(q.Text)
		if text == "" {
			return "", nil, fmt.Errorf("questions[%d].text 不能为空", i)
		}
		if len([]rune(text)) > maxAgentAskTextLen {
			return "", nil, fmt.Errorf("questions[%d].text 不得超过 %d 个字符", i, maxAgentAskTextLen)
		}
		if len(q.Options) > maxAgentAskOptions {
			return "", nil, fmt.Errorf("questions[%d].options 不得超过 %d 个", i, maxAgentAskOptions)
		}
		opts := make([]string, 0, len(q.Options))
		for j, o := range q.Options {
			o = strings.TrimSpace(o)
			if len([]rune(o)) > maxAgentAskOptionLen {
				return "", nil, fmt.Errorf("questions[%d].options[%d] 不得超过 %d 个字符", i, j, maxAgentAskOptionLen)
			}
			if o != "" {
				opts = append(opts, o)
			}
		}
		qm := map[string]any{"id": id, "text": text}
		if len(opts) > 0 {
			qm["options"] = opts
		}
		if q.Multiple {
			qm["multiple"] = true
		}
		questions = append(questions, qm)
		if first == "" {
			first = id
		}
	}
	if first == "" {
		first = fmt.Sprintf("%s-%d", defaultAgentAskIDPref, turnSeq)
	}
	return first, questions, nil
}

// 编译期断言：保证 json.RawMessage 用法与 import 收敛。
var _ = strconv.Itoa
