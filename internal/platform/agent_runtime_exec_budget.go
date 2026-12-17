package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 预算与用量 ----

type agentBudgetSpec struct {
	MaxModelCalls *int
	MaxTokens     *int64
	MaxWrites     *int
	DeadlineAt    *time.Time
}

func parseAgentBudget(raw json.RawMessage) agentBudgetSpec {
	var out agentBudgetSpec
	if len(bytes.TrimSpace(raw)) == 0 {
		return out
	}
	var m struct {
		MaxModelCalls *int    `json:"maxModelCalls"`
		MaxTokens     *int64  `json:"maxTokens"`
		MaxWrites     *int    `json:"maxWrites"`
		DeadlineAt    *string `json:"deadlineAt"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return out
	}
	out.MaxModelCalls, out.MaxTokens, out.MaxWrites = m.MaxModelCalls, m.MaxTokens, m.MaxWrites
	if m.DeadlineAt != nil {
		if t, err := time.Parse(time.RFC3339, *m.DeadlineAt); err == nil {
			out.DeadlineAt = &t
		}
	}
	return out
}

// agentUsedCounters 是 agent_task.used 中运行时的计数（与 used.skills / used.context / used.revokedSkillCaps 等并列保存）。
type agentUsedCounters struct {
	ModelCalls   int
	InputTokens  int64
	OutputTokens int64
	Writes       int
	Failures     int
	// DeadlineAt 是已持久化的有效墙钟截止时间（首次运行时写入；恢复默认任务时顺延）。
	DeadlineAt *time.Time
}

func parseAgentUsedDeadline(raw json.RawMessage) *time.Time {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	v, ok := m["deadlineAt"]
	if !ok {
		return nil
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func (u agentUsedCounters) totalTokens() int64 { return u.InputTokens + u.OutputTokens }

func parseAgentUsedCounters(raw json.RawMessage) agentUsedCounters {
	var m map[string]json.RawMessage
	var out agentUsedCounters
	if json.Unmarshal(raw, &m) != nil {
		return out
	}
	if v, ok := m["modelCalls"]; ok {
		_ = json.Unmarshal(v, &out.ModelCalls)
	}
	if v, ok := m["inputTokens"]; ok {
		_ = json.Unmarshal(v, &out.InputTokens)
	}
	if v, ok := m["outputTokens"]; ok {
		_ = json.Unmarshal(v, &out.OutputTokens)
	}
	if v, ok := m["writes"]; ok {
		_ = json.Unmarshal(v, &out.Writes)
	}
	if v, ok := m["failures"]; ok {
		_ = json.Unmarshal(v, &out.Failures)
	}
	if v, ok := m["deadlineAt"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				out.DeadlineAt = &t
			}
		}
	}
	return out
}

func applyAgentUsedCounters(m map[string]json.RawMessage, u agentUsedCounters) error {
	set := func(key string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		m[key] = b
		return nil
	}
	errs := []error{
		set("modelCalls", u.ModelCalls), set("inputTokens", u.InputTokens), set("outputTokens", u.OutputTokens),
		set("writes", u.Writes), set("failures", u.Failures),
	}
	if u.DeadlineAt != nil {
		errs = append(errs, set("deadlineAt", u.DeadlineAt.UTC().Format(time.RFC3339)))
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// mutateAgentUsed 在任务行锁内读改写 used（保留 skills/context/revokedSkillCaps 等其它键）。
func (s *Service) mutateAgentUsed(ctx context.Context, taskID uuid.UUID, fn func(*agentUsedCounters) error) (agentUsedCounters, error) {
	var out agentUsedCounters
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		rawMap := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(task.Used)) > 0 {
			if err := json.Unmarshal(task.Used, &rawMap); err != nil {
				rawMap = map[string]json.RawMessage{}
			}
		}
		u := parseAgentUsedCounters(task.Used)
		if err := fn(&u); err != nil {
			return err
		}
		if err := applyAgentUsedCounters(rawMap, u); err != nil {
			return fmt.Errorf("编码任务 used: %w", err)
		}
		b, err := json.Marshal(rawMap)
		if err != nil {
			return fmt.Errorf("编码任务 used: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb, updated_at = GREATEST(updated_at, $3) WHERE id = $1`,
			taskID, string(b), s.d.Now()); err != nil {
			return fmt.Errorf("更新任务 used: %w", err)
		}
		out = u
		return nil
	})
	return out, err
}

func agentBudgetError(msg string) *contract.Error {
	return contract.Errorf(contract.CodeBudgetExceeded, "%s", msg)
}

func agentIsBudgetError(err error) *contract.Error {
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeBudgetExceeded {
		return ce
	}
	return nil
}

func (s *Service) reserveAgentModelCall(ctx context.Context, taskID uuid.UUID, b agentBudgetSpec) (agentUsedCounters, error) {
	return s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
		if b.MaxModelCalls != nil && u.ModelCalls >= *b.MaxModelCalls {
			return agentBudgetError("任务预算已用尽：模型调用次数已达上限")
		}
		if b.MaxTokens != nil && u.totalTokens() >= *b.MaxTokens {
			return agentBudgetError("任务预算已用尽：模型 token 用量已达上限")
		}
		u.ModelCalls++
		return nil
	})
}

func (s *Service) addAgentUsage(ctx context.Context, taskID uuid.UUID, usage AgentUsage) (agentUsedCounters, error) {
	return s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
		u.InputTokens += usage.InputTokens
		u.OutputTokens += usage.OutputTokens
		u.Failures = 0
		return nil
	})
}

func (s *Service) reserveAgentWrite(ctx context.Context, taskID uuid.UUID, b agentBudgetSpec) (agentUsedCounters, error) {
	return s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
		if b.MaxWrites != nil && u.Writes >= *b.MaxWrites {
			return agentBudgetError("任务预算已用尽：写操作次数已达上限")
		}
		u.Writes++
		return nil
	})
}

func (s *Service) addAgentFailure(ctx context.Context, taskID uuid.UUID) (agentUsedCounters, error) {
	return s.mutateAgentUsed(ctx, taskID, func(u *agentUsedCounters) error {
		u.Failures++
		return nil
	})
}

// ---- 任务结束/迁移辅助 ----

func agentIsTerminalErr(err error) bool {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code == contract.CodeConflict || ce.Code == contract.CodeNotFound
	}
	return false
}

// agentTransitionOrCurrent 执行任务状态迁移；若任务已被并发取消/进入终态（conflict），返回当前任务以最新状态为准。
func (s *Service) agentTransitionOrCurrent(ctx context.Context, in TransitionTaskInput) (*Task, error) {
	t, err := s.TransitionTask(ctx, in)
	if err == nil {
		return t, nil
	}
	if agentIsTerminalErr(err) {
		if cur, gerr := s.GetTask(ctx, in.TaskID); gerr == nil {
			return cur, nil
		}
	}
	return nil, err
}

// agentToolErrorMayHaveUnknownResult 报告有副作用工具的错误是否可能发生在副作用已产生之后（结果未知）：
// 仅 unavailable/internal 视为未知；forbidden/invalid_input/not_found/conflict/rule_violated/rate_limited 等
// 属于执行前/事务内可确定的拒绝，可安全回灌模型而不重复执行（审计 H1）。
func agentToolErrorMayHaveUnknownResult(ce *contract.Error) bool {
	if ce == nil {
		return true
	}
	switch ce.Code {
	case contract.CodeUnavailable, contract.CodeInternal:
		return true
	default:
		return false
	}
}

func (s *Service) failAgentTask(ctx context.Context, taskID uuid.UUID, reason, message string) (*Task, error) {
	return s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
		TaskID: taskID, To: TaskFailed, Trigger: TriggerFail, Err: &TaskError{Reason: reason, Message: message},
	})
}

func (s *Service) blockAgentTask(ctx context.Context, taskID uuid.UUID, message string) (*Task, error) {
	if message == "" {
		message = defaultTaskErrorMessage(ReasonIncompleteEffect)
	}
	t, err := s.agentTransitionOrCurrent(ctx, TransitionTaskInput{
		TaskID: taskID, To: TaskBlocked, Trigger: TriggerIncompleteEffect,
		Err: &TaskError{Reason: ReasonIncompleteEffect, Message: message},
	})
	if err == nil && t != nil && t.State == TaskBlocked {
		s.emitPendingEffects(ctx, taskID)
	}
	return t, err
}

// agentEmitEvent 尽力写任务事件（SSE/时间线）；事件写失败不阻断回合推进。
func (s *Service) agentEmitEvent(ctx context.Context, taskID uuid.UUID, typ string, payload any) {
	if _, err := s.AppendTaskEvent(context.WithoutCancel(ctx), taskID, typ, payload); err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("写 Agent 任务事件失败", "taskId", taskID.String(), "type", typ, "err", err)
		}
	}
}

func truncateAgentRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
