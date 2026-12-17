package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Agent 模型调用计费（20.5.5）：每次模型调用前按当前生效价目预扣（BillingReserve 同事务落 usage_record 并占用
// org/department/user 三层额度），响应后按实际 usage 结算（BillingSettle）；失败/取消按 0 用量释放预扣。
// 预扣与结算都在短数据库事务内完成，模型网络调用在事务之外（与 20.5.5 一致）。
// 计费失败按失败关闭处理：预扣超预算 → budget_exhausted；价目缺失/其他预扣或结算错误 → model_unavailable。

// BillingCallInput 是通用模型调用计费预扣输入（Agent 任务与构建/数据助手共用；20.5.5）。
type BillingCallInput struct {
	UserID         uuid.UUID
	App            string
	TaskID         *uuid.UUID
	ConversationID *uuid.UUID
	Purpose        string // build | data | personal | skill
	ModelID        string
	PromptTokens   int64
	MaxTokens      int64
	RequestID      string
	DepartmentID   *uuid.UUID
	Bot            bool // 企业机器人调用（ADR-395）：计到 DepartmentID 与组织，不计到个人
}

// BillingReserveCall 按当前价目估算并预扣一次模型调用（单事务：读价目→估算→BillingReserve；预算/日限额/缺账户/价目缺失失败关闭）。
func (s *Service) BillingReserveCall(ctx context.Context, in BillingCallInput) (*BillingReservation, error) {
	var out *BillingReservation
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		est := int64(0)
		rates, err := s.totalModelPrice(ctx, tx, in.ModelID, now)
		if err == nil {
			if est, err = calculateBillingCost(BillingUsage{InputTokens: in.PromptTokens, OutputTokens: in.MaxTokens}, rates); err != nil {
				return fmt.Errorf("估算模型费用: %w", err)
			}
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodePriceMissing {
			return err
		}
		// 价目缺失时由 BillingReserve 按计费开关决定：只计量模式按 0 元放行，拦截模式返回 price_missing（ADR-196）。
		out, err = s.BillingReserve(ctx, tx, BillingReserveInput{
			UserID: in.UserID, TaskID: in.TaskID, ConversationID: in.ConversationID,
			App: in.App, Purpose: in.Purpose, ModelID: in.ModelID, RequestID: in.RequestID, EstimateMicros: est,
			DepartmentID: in.DepartmentID, Bot: in.Bot,
		})
		return err
	})
	if err != nil {
		// 事务已回滚、连接已归还之后再写拒绝审计（ADR-320）。
		return nil, s.WriteBillingReserveRejectionAudit(ctx, err)
	}
	return out, nil
}

// BillingSettleCall 按实际 token 结算预扣（带短重试；最终失败写待对账审计并返回错误；调用方应传脱离取消的短上下文）。
func (s *Service) BillingSettleCall(ctx context.Context, res *BillingReservation, inputTokens, outputTokens int64) error {
	if res == nil {
		return nil
	}
	u := AgentUsage{InputTokens: inputTokens, OutputTokens: outputTokens}
	err := s.settleAgentBillingWithRetry(ctx, res, u)
	if err != nil {
		s.auditBillingSettleFailed(ctx, res.UserID, nil, res, u, err)
	}
	return err
}

// BillingSettleUsage 按给定用量结算预扣（可带 Estimated 标记，ADR-197）；失败语义同 BillingSettleCall。
func (s *Service) BillingSettleUsage(ctx context.Context, res *BillingReservation, u BillingUsage) error {
	if res == nil {
		return nil
	}
	au := AgentUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens, Estimated: u.Estimated}
	err := s.settleAgentBillingWithRetry(ctx, res, au)
	if err != nil {
		s.auditBillingSettleFailed(ctx, res.UserID, nil, res, au, err)
	}
	return err
}

// BillingReleaseCall 按 0 用量释放预扣（模型未调用/失败/取消时）。
func (s *Service) BillingReleaseCall(ctx context.Context, res *BillingReservation) error {
	if res == nil {
		return nil
	}
	return s.settleAgentBilling(ctx, res, AgentUsage{})
}

// reserveAgentBilling 预扣一次 Agent 模型调用费用（任务绑定 + purpose；promptTokens/maxTokens 为估算量，实际以响应 usage 结算）。
func (s *Service) reserveAgentBilling(ctx context.Context, task *Task, modelID, purpose string, promptTokens, maxTokens int64) (*BillingReservation, error) {
	taskID, convID := task.ID, task.ConversationID
	if purpose == "" {
		purpose = "personal"
	}
	return s.BillingReserveCall(ctx, BillingCallInput{
		UserID: task.UserID, TaskID: &taskID, ConversationID: &convID,
		Purpose: purpose, ModelID: modelID, PromptTokens: promptTokens, MaxTokens: maxTokens,
		RequestID: fmt.Sprintf("agent:%s:%d", task.ID, s.d.Now().UnixNano()),
	})
}

// settleAgentBilling 按实际 usage 结算预扣（差额回补/补扣、写 billing_daily/cost）。
func (s *Service) settleAgentBilling(ctx context.Context, res *BillingReservation, u AgentUsage) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.BillingSettle(ctx, tx, res, BillingUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens, Estimated: u.Estimated})
	})
}

// settleAgentBillingWithRetry 在模型成功返回后按实际 usage 结算；对 DB 暂态错误做 3 次短重试（100ms/300ms/800ms），
// 调用方应传脱离请求取消的短上下文（审计 H1/H2）。仍失败时调用方记录待对账审计并失败关闭；1h 后预扣回收仍可能按 0 结清
// （持久 DB 故障/逻辑冲突下财务残余，审计 platform.billing.settle 保留实际 usage 供人工对账）。
func (s *Service) settleAgentBillingWithRetry(ctx context.Context, res *BillingReservation, u AgentUsage) error {
	backoffs := []time.Duration{100 * time.Millisecond, 300 * time.Millisecond, 800 * time.Millisecond}
	var err error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if err = s.settleAgentBilling(ctx, res, u); err == nil {
			return nil
		}
		// 已超时回收/已结算等逻辑冲突无需重试。
		if ce := contract.AsError(err); ce != nil && (ce.Code == contract.CodeConflict || ce.Code == contract.CodeNotFound || ce.Code == contract.CodeInvalidInput) {
			return err
		}
		if attempt < len(backoffs) {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(backoffs[attempt]):
			}
		}
	}
	return err
}

// auditBillingSettleFailed 在模型已成功返回但计费结算最终失败时写独立审计（capability_id=platform.billing.settle，
// outcome=error），记录 task/usageRecord/实际 token 用量，供财务对账（1h 回收可能把预扣按 0 结清；审计是持久补偿线索）。
func (s *Service) auditBillingSettleFailed(ctx context.Context, userID uuid.UUID, taskID *uuid.UUID, res *BillingReservation, u AgentUsage, cause error) {
	argsMap := map[string]any{
		"usageRecordId": res.UsageRecordID, "reservedMicros": res.EstimateMicros,
		"inputTokens": u.InputTokens, "outputTokens": u.OutputTokens, "error": cause.Error(),
	}
	if taskID != nil {
		argsMap["taskId"] = *taskID
	}
	args, err := json.Marshal(argsMap)
	if err != nil {
		return
	}
	summary, _ := json.Marshal(map[string]any{"reason": "settle_failed", "inputTokens": u.InputTokens, "outputTokens": u.OutputTokens})
	uid := userID
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if aerr := store.InTx(auditCtx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: uid.String()}}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: s.d.Now(), UserID: &uid, CapabilityID: "platform.billing.settle", Outcome: "error",
			Args: args, ResultSummary: summary,
		})
		return err
	}); aerr != nil && s.d.Logger != nil {
		s.d.Logger.Error("写模型费用结算失败审计失败（请人工对账）", "userId", userID.String(), "usageRecordId", res.UsageRecordID, "inputTokens", u.InputTokens, "outputTokens", u.OutputTokens, "error", aerr)
	}
}

// releaseAgentBilling 按 0 用量释放预扣（模型调用失败/取消/未知时；预留额度退回，写 usage_record cost=0）。
func (s *Service) releaseAgentBilling(ctx context.Context, res *BillingReservation) error {
	return s.settleAgentBilling(ctx, res, AgentUsage{})
}

// agentBillingFailMessage 把计费错误映射为业务文案与任务错误 reason。
func agentBillingFailMessage(err error, stage string) (reason, msg string) {
	reason = ReasonModelUnavailable
	ce := contract.AsError(err)
	if stage == "settle" {
		if ce != nil && ce.Message != "" {
			return reason, "结算模型费用失败：" + ce.Message
		}
		return reason, "结算模型费用失败，已停止本次任务；请稍后重试或联系管理员（实际用量已记录待对账）"
	}
	if ce != nil {
		switch ce.Code {
		case contract.CodeBudgetExceeded:
			reason = ReasonBudgetExhausted
			msg = ce.Message
		case contract.CodePriceMissing:
			msg = ce.Message
		default:
			if ce.Message != "" {
				msg = "预扣模型费用失败：" + ce.Message
			}
		}
	}
	if msg == "" {
		msg = "预扣模型费用失败，已停止本次任务；请稍后重试或联系管理员"
	}
	return reason, msg
}

// agentUsageOrEstimate 在提供方没有返回 usage（输入输出均为 0）时按请求估算 token 与输出字节估算 usage 并标记 Estimated（ADR-197）。
func agentUsageOrEstimate(resp *AgentModelResponse, promptTokens int64) AgentUsage {
	if resp == nil {
		return AgentUsage{}
	}
	if resp.Usage.InputTokens != 0 || resp.Usage.OutputTokens != 0 || resp.Usage.CacheReadTokens != 0 || resp.Usage.CacheWriteTokens != 0 {
		return resp.Usage
	}
	outBytes := 0
	for _, b := range resp.Content {
		outBytes += len(b.Text) + len(b.Input) + len(b.Name)
	}
	eu := EstimateMissingUsage(BillingUsage{}, int(promptTokens)*billingBytesPerToken, outBytes)
	return AgentUsage{InputTokens: eu.InputTokens, OutputTokens: eu.OutputTokens, Estimated: eu.Estimated}
}

// agentQuotaBusyMaxWait 是每日配额在途占满时单次等待的上限（随后重新推进本回合）。
const agentQuotaBusyMaxWait = 5 * time.Second

// agentQuotaBusy 处理「每日配额只是被在途预占占满」（ADR-197）：退回本回合已占用的模型调用次数，累计一次失败，
// 等待片刻后让 RunTask 重新推进（任务保持 running）；连续 MaxModelFailures 次仍占满才 failed，文案为稍后重试而非明天再试。
func (s *Service) agentQuotaBusy(ctx context.Context, taskID uuid.UUID, opts AgentRuntimeOptions, ce *contract.Error) (*AgentAdvanceResult, error) {
	used, err := s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
		if u.ModelCalls > 0 {
			u.ModelCalls--
		}
		u.Failures++
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.agentEmitEvent(ctx, taskID, TaskEventTurnFailed, map[string]any{"reason": "quota_busy", "retryable": true, "failures": used.Failures})
	limit := opts.MaxModelFailures
	if limit <= 0 {
		limit = DefaultAgentMaxModelFailures
	}
	if used.Failures >= limit {
		updated, ferr := s.failAgentTask(ctx, taskID, ReasonModelError, "同时进行的模型调用较多，今日剩余额度暂时被占满，请稍后重试")
		if ferr != nil {
			return nil, ferr
		}
		return &AgentAdvanceResult{Task: updated, Finished: updated == nil || updated.State != TaskRunning}, nil
	}
	wait := time.Duration(ce.RetryAfterMs) * time.Millisecond
	if wait <= 0 || wait > agentQuotaBusyMaxWait {
		wait = agentQuotaBusyMaxWait
	}
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
	cur, err := s.GetTask(context.WithoutCancel(ctx), taskID)
	if err != nil {
		return nil, err
	}
	return &AgentAdvanceResult{Task: cur, Finished: cur.State != TaskRunning}, ctx.Err()
}
