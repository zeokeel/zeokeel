package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 优雅收尾（第 20.3.7 节，ADR-308）：到达任一上限时不直接失败，而是做一次不带工具、输出受限的收尾调用，
// 让员工拿到阶段性结论；任务转 blocked(budget_exhausted)，员工点 "继续" 在同一任务上追加一份预算。

const (
	agentWrapUpMaxTokens = 2000

	agentWrapUpPrompt = "【运行时提示】这个任务已达到本次的上限，请不要再调用工具。请用业务语言给员工写一段阶段性结论：" +
		"已经完成了什么、得到了哪些结果，还有哪些没完成、接下来需要做什么。员工可以点“继续”让你接着完成。"
	agentNearLimitPrompt = "【运行时提示】这个任务可用的步骤 / 时间即将用完：请停止调用工具，总结已完成的内容和还没完成的部分。"
	agentContinuePrompt  = "【运行时提示】员工选择继续这个任务，请接着完成还没完成的部分。"
)

// agentBillingReserveError 标记计费预扣失败（余额 / 预算不足、价目缺失等），区别于每日上限与模型错误。
type agentBillingReserveError struct{ err error }

func (e *agentBillingReserveError) Error() string {
	return "预扣模型费用失败: " + e.err.Error()
}
func (e *agentBillingReserveError) Unwrap() error { return e.err }

// agentMeteredCall 执行一次不在主回合流程里的模型调用（收尾 / 摘要压缩）：照常经每日 token 上限、计费预扣与结算，
// 并把用量计入任务 used（不计入模型调用次数）。预扣 / 配额不足返回错误，不调用模型。
func (s *Service) agentMeteredCall(ctx context.Context, task *Task, opts AgentRuntimeOptions, req *AgentModelRequest) (*AgentModelResponse, error) {
	if opts.Model == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "AI 模型尚未配置")
	}
	now := s.d.Now()
	prompt := agentEstimatePromptTokens(req.System, req.Messages, req.Tools)
	atomicQuota, _ := opts.Quota.(AgentQuotaAtomic)
	var quotaReserved int64
	if opts.Quota != nil {
		if atomicQuota != nil {
			quotaReserved = int64(req.MaxTokens) + prompt
			if err := atomicQuota.ReserveTokens(ctx, now, quotaReserved); err != nil {
				return nil, err
			}
		} else {
			used, limit, err := opts.Quota.TokensToday(ctx, now)
			if err != nil {
				return nil, err
			}
			if limit > 0 && used >= limit {
				return nil, agentBudgetError("今日模型用量已达上限")
			}
		}
	}
	releaseQuota := func(actual int64) {
		if atomicQuota != nil && quotaReserved > 0 {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			if err := atomicQuota.SettleTokens(bg, now, quotaReserved, actual); err != nil && s.d.Logger != nil {
				s.d.Logger.Warn("结算每日 token 配额失败", "taskId", task.ID.String(), "error", err)
			}
			cancel()
		}
	}
	var billRes *BillingReservation
	if opts.Billing != nil {
		var modelID string
		var binding any
		var err error
		if bf, ok := opts.Billing.(AgentBillingBindingFor); ok && req.Purpose != "" {
			// 带用途的计量调用（如 light 用途的会话标题，ADR-333）按用途冻结模型；其余调用不带用途，行为不变
			modelID, binding, err = bf.BillingBindingFor(ctx, req.Purpose)
		} else if bb, ok := opts.Billing.(AgentBillingBinding); ok {
			modelID, binding, err = bb.BillingBinding(ctx)
		} else {
			modelID, err = opts.Billing.BillingModel(ctx)
		}
		if err != nil {
			releaseQuota(0)
			return nil, err
		}
		req.Model, req.Binding = modelID, binding
		if modelID != "" {
			res, rerr := s.reserveAgentBilling(ctx, task, modelID, agentCallBillingPurpose(task, req), prompt, int64(req.MaxTokens))
			if rerr != nil {
				releaseQuota(0)
				return nil, &agentBillingReserveError{err: rerr}
			}
			billRes = res
		}
	}
	resp, err := opts.Model.Stream(ctx, *req, func(string) {})
	if err != nil {
		if billRes != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.releaseAgentBilling(bg, billRes)
			cancel()
		}
		releaseQuota(0)
		return nil, err
	}
	resp.Usage = agentUsageOrEstimate(resp, prompt)
	acct, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if billRes != nil {
		if berr := s.settleAgentBillingWithRetry(acct, billRes, resp.Usage); berr != nil {
			s.auditBillingSettleFailed(acct, task.UserID, &task.ID, billRes, resp.Usage, berr)
		}
	}
	actual := resp.Usage.InputTokens + resp.Usage.OutputTokens
	if atomicQuota != nil {
		releaseQuota(actual)
	} else if opts.Quota != nil {
		if qerr := opts.Quota.AddTokens(acct, now, actual); qerr != nil && s.d.Logger != nil {
			s.d.Logger.Warn("记录每日 token 用量失败", "taskId", task.ID.String(), "error", qerr)
		}
	}
	if _, uerr := s.addAgentUsage(acct, task.ID, resp.Usage); uerr != nil && s.d.Logger != nil {
		s.d.Logger.Warn("记录任务用量失败", "taskId", task.ID.String(), "error", uerr)
	}
	return resp, nil
}

// agentWrapUp 做一次收尾调用并把任务转 blocked(budget_exhausted)。base 是当前的检查点消息（不含 Skill / 记忆等临时资料）。
func (s *Service) agentWrapUp(ctx context.Context, task *Task, opts AgentRuntimeOptions, system string, base []AgentMessage, kind, detail string) (*AgentAdvanceResult, error) {
	taskID := task.ID
	s.agentEmitEvent(ctx, taskID, TaskEventBudgetStop, map[string]any{"kind": kind, "detail": detail})
	prompt := agentWrapUpPrompt
	if kind == agentStopNoProgress {
		prompt = agentNoProgressWrapUpPrompt
	}
	msgs := agentAppendUserNote(base, prompt)
	maxTokens := agentWrapUpMaxTokens
	if opts.MaxOutputTokens > 0 && opts.MaxOutputTokens < maxTokens {
		maxTokens = opts.MaxOutputTokens
	}
	req := AgentModelRequest{System: system, Messages: msgs, MaxTokens: maxTokens}
	message := agentBudgetStopMessageNoSummary(kind)
	var turn *TurnRecord
	if opts.Model != nil {
		t, err := s.BeginTurn(ctx, BeginTurnInput{TaskID: taskID, Request: encodeAgentTurnRequest(req, task.ToolsVersion)})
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
		turn = t
		s.agentEmitEvent(ctx, taskID, TaskEventTurnStarted, map[string]any{"seq": turn.Seq, "toolsVersion": task.ToolsVersion, "toolCount": 0, "wrapUp": true})
		resp, merr := s.agentMeteredCall(ctx, task, opts, &req)
		if merr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if s.d.Logger != nil {
				s.d.Logger.WarnContext(ctx, "收尾调用未执行", "taskId", taskID.String(), "err", merr)
			}
			var be *agentBillingReserveError
			if errors.As(merr, &be) {
				if ce := contract.AsError(be.err); ce != nil && ce.Code == contract.CodeBudgetExceeded {
					message = agentBudgetStopMessageNoSummary(agentStopBalance)
				}
			}
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, _ = s.FailTurn(bg, FailTurnInput{TaskID: taskID, Seq: turn.Seq, Response: json.RawMessage(`{"error":"收尾调用未执行"}`)})
			cancel()
			s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"seq": turn.Seq, "reason": "wrap_up_skipped"})
		} else {
			var text strings.Builder
			for _, b := range resp.Content {
				if b.Type == AgentBlockText {
					text.WriteString(b.Text)
				}
			}
			summary := truncateAgentRunes(strings.TrimSpace(text.String()), maxAgentSummaryLen)
			blocks := []AgentContentBlock{{Type: AgentBlockText, Text: summary}}
			respRaw, _ := json.Marshal(AgentModelResponse{Content: blocks, StopReason: resp.StopReason, Usage: resp.Usage})
			if _, cerr := s.CompleteTurn(ctx, CompleteTurnInput{TaskID: taskID, Seq: turn.Seq, Response: respRaw, ToolCalls: []TurnToolCall{},
				CheckpointMessages: encodeAgentMessages(appendAgentNextMessages(msgs, blocks, nil))}); cerr != nil && !agentIsTerminalErr(cerr) {
				return nil, cerr
			}
			s.agentEmitEvent(ctx, taskID, TaskEventAssistantMessage, map[string]any{
				"seq": turn.Seq, "text": truncateAgentRunes(summary, maxAgentEventTextLen), "stopReason": resp.StopReason, "toolCalls": []map[string]any{},
			})
			s.agentEmitEvent(ctx, taskID, TaskEventTurnCompleted, map[string]any{
				"seq": turn.Seq, "stopReason": resp.StopReason, "toolCalls": 0,
				"inputTokens": resp.Usage.InputTokens, "outputTokens": resp.Usage.OutputTokens,
			})
			if summary != "" {
				s.appendAgentAssistantMessage(context.WithoutCancel(ctx), taskID, summary)
				message = agentBudgetStopMessage(kind)
			}
		}
	}
	updated, err := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
		TaskID: taskID, To: TaskBlocked, Trigger: TriggerBudgetExhausted,
		Err: &TaskError{Reason: ReasonBudgetExhausted, Message: message},
	})
	if err != nil {
		return nil, err
	}
	return &AgentAdvanceResult{Task: updated, Turn: turn, Finished: updated == nil || updated.State != TaskRunning}, nil
}
