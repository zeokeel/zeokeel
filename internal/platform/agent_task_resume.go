package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// CancelTask 取消任务（内部领域 API，不做用户权限判定；能力层先校验归属）。
// 第 20.3.4 节：任意非终态 → cancelled；终态不可逆（返回 conflict）。沙箱进程组回收由调度器/运行时层在任务终态后执行。
func (s *Service) CancelTask(ctx context.Context, taskID uuid.UUID, actor *uuid.UUID) (*Task, error) {
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		out, err = s.cancelTaskTx(ctx, tx, task, actor)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.afterTaskCancelled(taskID)
	return out, nil
}

// resumeTaskTx 在已锁定任务行的事务内执行 blocked → 继续（第 20.3.4 节检查点与恢复点）：
// 取最新检查点，从 turn_seq+1 继续；尚无检查点则退回 queued 重头开始；
// 任意有副作用且结果未记录的回合、检查点之后未完成但含任何副作用（即使结果已记录）的回合、或检查点落后于已完成回合时返回 conflict，不自动重做（B2）。
func (s *Service) resumeTaskTx(ctx context.Context, tx pgx.Tx, task *Task, actor *uuid.UUID, acknowledgeEffects bool) (*ResumeResult, error) {
	cp, err := s.latestCheckpointTx(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	turns, err := s.listTurnsTx(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	cpTurn := 0
	if cp != nil {
		cpTurn = cp.TurnSeq
	}
	plan, err := PlanResume(task.State, cpTurn, turns)
	if err != nil {
		// 用户显式确认“已记录的副作用结果无误，继续执行”：把检查点之后未完成但已有结果的副作用回合
		// 写入检查点（assistant tool_use + tool_result 成对），再继续下一回合（审计 B2 继续入口）。
		if !acknowledgeEffects || task.State != TaskBlocked {
			return nil, err
		}
		ackPlan, ackCP, aerr := s.planAcknowledgeEffectsResumeTx(ctx, tx, task, cp, cpTurn, turns)
		if aerr != nil {
			return nil, aerr
		}
		plan, cp = ackPlan, ackCP
	}
	// 清理恢复点之后的未完成回合（PlanResume 已保证它们没有已完成的、也没有未记录结果的副作用），
	// 使下一次 BeginTurn 的 MAX(seq)+1 正好等于 ResumeFromTurn（恢复点唯一确定）。
	if plan.Restarted {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.agent_turn_record WHERE task_id = $1`, task.ID); err != nil {
			return nil, fmt.Errorf("清理重试回合: %w", err)
		}
	} else if plan.CheckpointTurnSeq > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.agent_turn_record WHERE task_id = $1 AND seq > $2`, task.ID, plan.CheckpointTurnSeq); err != nil {
			return nil, fmt.Errorf("清理检查点之后的回合: %w", err)
		}
	}
	// 每用户 3 并行上限同样约束 blocked → running 的恢复（blocked → queued 重头不占运行槽位）。
	if plan.To == TaskRunning {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent:user:"+task.UserID.String()); err != nil {
			return nil, fmt.Errorf("锁定用户运行计数: %w", err)
		}
		var others int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.agent_task
WHERE user_id = $1 AND id <> $2 AND state IN ('running','waiting_user','waiting_approval','waiting_external')`, task.UserID, task.ID).Scan(&others); err != nil {
			return nil, fmt.Errorf("统计用户活跃任务: %w", err)
		}
		if others >= MaxActiveTasksPerUser {
			return nil, contract.Errorf(contract.CodeConflict, "同时运行的任务已达 %d 个，请先完成或取消其他任务", MaxActiveTasksPerUser)
		}
	}
	// 默认墙钟任务：blocked 等待不计入；继续时从现在重新计时（显式 deadlineAt 不延长）。
	if err := s.extendDefaultAgentDeadlineTx(ctx, tx, task, s.d.Now()); err != nil {
		return nil, err
	}
	// 因任务上限暂停（ADR-308）：员工点 "继续" 即追加一份预算并重新计时（含显式 deadlineAt）。
	if err := s.grantAgentBudgetTx(ctx, tx, task, s.d.Now()); err != nil {
		return nil, err
	}
	extra := &taskStateChangePayload{
		CheckpointTurnSeq: &plan.CheckpointTurnSeq,
		ResumeFromTurn:    &plan.ResumeFromTurn,
		Restarted:         plan.Restarted,
	}
	updated, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
		TaskID: task.ID, To: plan.To, Trigger: TriggerContinue, Actor: actor,
	}, extra)
	if err != nil {
		return nil, err
	}
	return &ResumeResult{Task: updated, Plan: plan, Checkpoint: cp}, nil
}

// ResumeTask 继续 blocked 任务（内部领域 API；能力层先校验归属）。
func (s *Service) ResumeTask(ctx context.Context, taskID uuid.UUID, actor *uuid.UUID) (*ResumeResult, error) {
	return s.ResumeTaskWithOptions(ctx, taskID, actor, false)
}

// ResumeTaskWithOptions 继续 blocked 任务；acknowledgeEffects=true 时允许用户确认“检查点之后未完成但副作用结果已记录”
// 的回合（把这些回合写入检查点后继续），用于 B2 blocked(incomplete_effect) 的人工确认继续入口。
func (s *Service) ResumeTaskWithOptions(ctx context.Context, taskID uuid.UUID, actor *uuid.UUID, acknowledgeEffects bool) (*ResumeResult, error) {
	var out *ResumeResult
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		out, err = s.resumeTaskTx(ctx, tx, task, actor, acknowledgeEffects)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// planAcknowledgeEffectsResumeTx 在用户确认副作用结果后构造安全检查点：
//   - 任意回合存在“有副作用无结果” → 仍 conflict（不能替用户猜结果）；
//   - 检查点之后必须全部是未完成且副作用均有结果的回合（若含 done 回合则恢复点不唯一）；
//   - 每个回合必须有持久化响应（assistant tool_use 与 tool_result 成对；缺失则拒绝，提示取消重试）；
//   - 写入检查点并把回合置 done，返回从最后一回合之后继续的 ResumePlan。
func (s *Service) planAcknowledgeEffectsResumeTx(ctx context.Context, tx pgx.Tx, task *Task, cp *Checkpoint, cpTurn int, turns []TurnRecord) (ResumePlan, *Checkpoint, error) {
	ordered := append([]TurnRecord(nil), turns...)
	slices.SortFunc(ordered, func(a, b TurnRecord) int { return a.Seq - b.Seq })
	for _, t := range ordered {
		if t.HasUnresolvedSideEffect() {
			return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
				"第 %d 回合有副作用但结果未记录，不能确认继续；请先确认执行结果或取消任务", t.Seq)
		}
	}
	var after []TurnRecord
	for _, t := range ordered {
		if t.Seq > cpTurn {
			after = append(after, t)
		}
	}
	if len(after) == 0 {
		return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict, "没有需要确认的未完成回合")
	}
	for _, t := range after {
		if t.State == TurnDone {
			return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
				"最新检查点（第 %d 回合）落后于已完成的第 %d 回合，无法安全确定恢复点", cpTurn, t.Seq)
		}
		if len(bytes.TrimSpace(t.Response)) == 0 {
			return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
				"第 %d 回合缺少模型响应，无法重建 assistant/tool_result 配对；请取消后重新发起", t.Seq)
		}
		for _, c := range t.ToolCalls {
			if !c.HasResult() {
				return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
					"第 %d 回合存在未完成调用（%s），不能确认继续", t.Seq, c.CapabilityID)
			}
		}
	}
	// 基础消息：优先最新检查点；无检查点时用第一个待确认回合的请求 messages（保留会话历史）；再退回 goal。
	var base []AgentMessage
	if cp != nil && len(bytes.TrimSpace(cp.Messages)) > 0 {
		base, _ = decodeAgentMessages(cp.Messages)
		base = stripAgentExternalMessages(base)
	}
	if len(base) == 0 {
		var req agentTurnRequestRecord
		if json.Unmarshal(after[0].Request, &req) == nil && len(req.Messages) > 0 {
			base = stripAgentExternalMessages(req.Messages)
		}
	}
	if len(base) == 0 {
		base = []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: task.Goal}}}}
	}
	now := s.d.Now()
	msgs := base
	lastSeq := cpTurn
	for _, t := range after {
		var resp AgentModelResponse
		if err := json.Unmarshal(t.Response, &resp); err != nil || len(resp.Content) == 0 {
			return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict, "第 %d 回合模型响应不可用，无法确认继续", t.Seq)
		}
		// 校验 assistant tool_use 与记录的调用一一配对（B2：避免手工/旧数据构造无 tool_use 的孤立 tool_result 或多余 tool_use）。
		callIDs := make(map[string]bool, len(t.ToolCalls))
		for _, c := range t.ToolCalls {
			callIDs[c.ID] = true
			paired := false
			for _, b := range resp.Content {
				if b.Type == AgentBlockToolUse && b.ID == c.ID {
					paired = true
					break
				}
			}
			if !paired {
				return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
					"第 %d 回合缺少与调用 %s 配对的 assistant tool_use，无法确认继续；请取消后重新发起", t.Seq, c.ID)
			}
		}
		for _, b := range resp.Content {
			if b.Type == AgentBlockToolUse && !callIDs[b.ID] {
				return ResumePlan{}, nil, contract.Errorf(contract.CodeConflict,
					"第 %d 回合存在未记录调用的 assistant tool_use（%s），无法确认继续；请取消后重新发起", t.Seq, b.ID)
			}
		}
		resultBlocks := make([]AgentContentBlock, 0, len(t.ToolCalls))
		for _, c := range t.ToolCalls {
			resultBlocks = append(resultBlocks, agentToolResultBlock(c.ID, string(c.Result), false))
		}
		msgs = appendAgentNextMessages(msgs, resp.Content, resultBlocks)
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET state = 'done', ended_at = $3
WHERE task_id = $1 AND seq = $2 AND state IN ('pending', 'streaming', 'failed')`, task.ID, t.Seq, now); err != nil {
			return ResumePlan{}, nil, fmt.Errorf("确认未完成回合 %d: %w", t.Seq, err)
		}
		lastSeq = t.Seq
	}
	saved, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: lastSeq, Messages: encodeAgentMessages(msgs)}, now)
	if err != nil {
		return ResumePlan{}, nil, err
	}
	return ResumePlan{To: TaskRunning, CheckpointTurnSeq: lastSeq, ResumeFromTurn: lastSeq + 1}, saved, nil
}
