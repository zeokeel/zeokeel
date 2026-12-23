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

// ---- 崩溃恢复与等待到期扫描（供调度器复用） ----

// OrphanTaskIDs 返回 state=running 且租约已过期的任务 ID（第 20.3.9 节 Orphans 查询，按租约到期时间升序）。
// running 且 lease_until 为 NULL 表示「待调度器领取」，不是孤儿。
func (s *Service) OrphanTaskIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = defaultOrphanScan
	}
	if limit > maxOrphanScan {
		limit = maxOrphanScan
	}
	now := s.d.Now()
	out := []uuid.UUID{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.agent_task
WHERE state = 'running' AND lease_until IS NOT NULL AND lease_until < $1
ORDER BY lease_until ASC, id ASC LIMIT $2`, now, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("扫描孤儿任务: %w", err)
	}
	return out, nil
}

// RecoverOrphanTask 应用第 20.3.9 节的崩溃恢复决策（任务须为 state=running 且租约过期，否则 conflict）：
//   - 没有回合 → 退回 queued（state_change / recover_restart）；
//   - 存在多个未完成回合 → blocked（无法自动确定恢复点）；
//   - 任意回合有副作用且结果未记录：只有当全部回合中恰好只有一条未决、且 resolved 给出可查到的幂等结果时，
//     才补写该工具调用结果并保持 running（recovered 事件）；否则 → blocked(incomplete_effect)，不自动重做；
//   - 无副作用 / 已 failed / 已 done → 保持 running 并释放租约（recovered 事件）。
//
// resolved 非空且非 JSON null 时补写「全部回合中唯一一条」未记录结果的副作用调用；多副作用未决一律 blocked。
func (s *Service) RecoverOrphanTask(ctx context.Context, taskID uuid.UUID, resolved json.RawMessage) (*OrphanRecoveryResult, error) {
	if len(bytes.TrimSpace(resolved)) > 0 {
		trimmed := bytes.TrimSpace(resolved)
		if !bytes.Equal(trimmed, []byte("null")) && !json.Valid(trimmed) {
			return nil, validationf("resolved", reasonInvalid, "幂等结果必须是合法 JSON")
		}
	}
	now := s.d.Now()
	var out *OrphanRecoveryResult
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		if task.State != TaskRunning {
			return contract.Errorf(contract.CodeConflict, "仅 running 任务可执行崩溃恢复（当前 %s）", task.State)
		}
		if task.LeaseUntil == nil || !task.LeaseUntil.Before(now) {
			return contract.Errorf(contract.CodeConflict, "任务租约未过期（或没有租约），不是待恢复的孤儿任务")
		}
		turns, err := s.listTurnsTx(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		plan := PlanOrphanRecovery(turns, resolved)
		switch plan.Action {
		case OrphanRecoverToQueued:
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET state = 'queued', waiting_for = NULL, error = NULL,
 lease_until = NULL, heartbeat_at = NULL, updated_at = GREATEST(updated_at, $2) WHERE id = $1`, task.ID, now); err != nil {
				return fmt.Errorf("孤儿任务退回队列: %w", err)
			}
			if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventStateChange, &taskStateChangePayload{
				From: TaskRunning, To: TaskQueued, Trigger: TriggerRecoverRestart,
			}, now); err != nil {
				return err
			}
		case OrphanRecoverToBlocked:
			e := TaskError{Reason: ReasonIncompleteEffect}
			if plan.Err != nil {
				e = *plan.Err
			}
			if e.Message == "" {
				e.Message = defaultTaskErrorMessage(e.Reason)
			}
			b, err := json.Marshal(e)
			if err != nil {
				return fmt.Errorf("编码任务 error: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET state = 'blocked', waiting_for = NULL, error = $2::jsonb,
 lease_until = NULL, heartbeat_at = NULL, updated_at = GREATEST(updated_at, $3) WHERE id = $1`, task.ID, string(b), now); err != nil {
				return fmt.Errorf("孤儿任务转 blocked: %w", err)
			}
			if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventStateChange, &taskStateChangePayload{
				From: TaskRunning, To: TaskBlocked, Trigger: TriggerIncompleteEffect, Reason: e.Reason, Error: &e,
			}, now); err != nil {
				return err
			}
			if err := s.notifyTaskStateTx(ctx, tx, task, TaskBlocked, &e, now); err != nil {
				return err
			}
		case OrphanRecoverToRunning:
			var callIndex *int
			if plan.ResolvedCallIndex >= 0 && plan.ResolvedTurnSeq > 0 {
				var target *TurnRecord
				for i := range turns {
					if turns[i].Seq == plan.ResolvedTurnSeq {
						target = &turns[i]
						break
					}
				}
				if target != nil && plan.ResolvedCallIndex < len(target.ToolCalls) {
					calls := slices.Clone(target.ToolCalls)
					calls[plan.ResolvedCallIndex].Result = rawJSON(bytes.TrimSpace(resolved))
					b, err := json.Marshal(calls)
					if err != nil {
						return fmt.Errorf("编码工具调用结果: %w", err)
					}
					if _, err := tx.Exec(ctx, `UPDATE platform.agent_turn_record SET tool_calls = $3::jsonb WHERE task_id = $1 AND seq = $2`,
						task.ID, target.Seq, string(b)); err != nil {
						return fmt.Errorf("补写幂等结果: %w", err)
					}
					idx := plan.ResolvedCallIndex
					callIndex = &idx
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET lease_until = NULL, heartbeat_at = NULL,
 updated_at = GREATEST(updated_at, $2) WHERE id = $1`, task.ID, now); err != nil {
				return fmt.Errorf("恢复 running 任务: %w", err)
			}
			if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventRecovered, &taskRecoveredPayload{
				From: TaskRunning, To: TaskRunning, ResolvedTurnSeq: plan.ResolvedTurnSeq, ResolvedCallIndex: callIndex, ResolvedCallID: plan.ResolvedCallID,
			}, now); err != nil {
				return err
			}
		default:
			return fmt.Errorf("未知的恢复动作 %q", plan.Action)
		}
		updated, err := s.loadTaskTx(ctx, tx, task.ID, false)
		if err != nil {
			return err
		}
		out = &OrphanRecoveryResult{Task: updated, Plan: plan}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExpiredWaitingTaskIDs 返回 waiting_for.expiresAt 已到期（含到期时刻）的 waiting_* 任务 ID（第 20.3.4 节 TTL 到期扫描）。
// waiting_for.expiresAt 以固定宽度 UTC 文本落库，这里直接按文本比较，命中 ix_task_waiting_expiry。
func (s *Service) ExpiredWaitingTaskIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = defaultOrphanScan
	}
	if limit > maxOrphanScan {
		limit = maxOrphanScan
	}
	now := s.d.Now()
	nowText := now.UTC().Format(waitingExpiryLayout)
	out := []uuid.UUID{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 除 waiting_for.expiresAt 到期外，waiting_approval 的冻结确认若已过期/被拒绝/执行失败，任务也不应再等满 24h（审计 H4 确认到期联动）。
		rows, err := tx.Query(ctx, `SELECT id FROM (
  SELECT id, (waiting_for->>'expiresAt') AS exp FROM platform.agent_task
   WHERE state LIKE 'waiting\_%' AND (waiting_for->>'expiresAt') <= $1
  UNION ALL
  SELECT t.id, COALESCE(pc.expires_at::text, t.waiting_for->>'expiresAt') AS exp FROM platform.agent_task t
    JOIN platform.pending_confirmation pc ON pc.id = CASE WHEN pg_input_is_valid(t.waiting_for->>'id', 'uuid') THEN (t.waiting_for->>'id')::uuid END
   WHERE t.state = 'waiting_approval'
     AND (pc.status IN ('rejected', 'expired', 'failed') OR (pc.status = 'pending' AND pc.expires_at <= $2))
) x ORDER BY exp ASC, id ASC LIMIT $3`, nowText, now, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("扫描到期等待任务: %w", err)
	}
	return out, nil
}

// agentJSONObjectOrNil 返回 JSON 对象原文；非对象/空/非法 JSON 返回 nil（用于 task.get result 与 done 事件 result，
// 与 outputSchema 的 object|null 对齐；RecoverOrphanTask 的 resolved 等任意 JSON 不直接外泄为非对象）。
func agentJSONObjectOrNil(raw json.RawMessage) json.RawMessage {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' || !json.Valid(t) {
		return nil
	}
	return t
}
