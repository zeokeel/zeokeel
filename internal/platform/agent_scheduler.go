package platform

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 调度器领域 API（第 20.3.6、20.3.9 节）：不依赖具体模型/沙箱实现，供 cmd 的 worker 循环调用。
//   - ClaimTasks：按 priority DESC、created_at ASC 领取 queued 任务，或领取 resume/等待恢复后
//     state=running 且 lease_until IS NULL 的任务；同会话只串行「执行中」（ADR-201）、每用户最多 MaxActiveTasksPerUser 个活跃任务；
//   - HeartbeatTask：续 lease 与 heartbeat（每 20 秒左右调用；运行中任务不得让租约过期）；
//   - MarkStalledTasks：running 且租约非空、心跳超过 AgentStalledAfter（2 分钟）→ blocked(stalled)；
//   - ExpireWaitingTasks：waiting_* 到期 → blocked(timeout)；
//   - RecoverOrphanTasks：租约过期的 running 任务按 20.3.9 逐项恢复。
//
// 不使用裸 goroutine；调用方（cmd/zeokeel 的 worker）用 internal/run 组织并发与优雅退出。
const (
	// DefaultAgentLease 是调度器领取任务后的默认租约（3 分钟；心跳间隔建议 20 秒，连续 2 分钟无心跳判 stalled）。
	DefaultAgentLease = 3 * time.Minute
	// AgentStalledAfter 是心跳超时阈值（第 20.3.4 节：心跳超 2 分钟 → blocked）。
	AgentStalledAfter = 2 * time.Minute
	// MaxActiveTasksPerUser 是每用户并行活跃任务上限（第 20.3.6 节：每用户 3 并行）。
	MaxActiveTasksPerUser = 3
	// AgentTurnPriority 是用户发起的对话任务（agent.turn）的优先级；priority ≥ 它的主任务另有 1 个
	// 独立领取名额，后台任务占满 MaxActiveTasksPerUser 时也不挡住人（第 20.3.6 节硬规则 1，ADR-473）。
	AgentTurnPriority = 100
	// MaxActiveTurnsPerUser 是对话任务独立名额数（第 20.3.6 节：agent.turn 每用户 1 并发）。
	MaxActiveTurnsPerUser = 1
)

// ClaimTasksInput 是 ClaimTasks 的参数：Limit 默认 10（最大 100）；Lease 默认 DefaultAgentLease；
// MaxPerUser 默认 MaxActiveTasksPerUser。
type ClaimTasksInput struct {
	Limit      int
	Lease      time.Duration
	MaxPerUser int
}

// ClaimTasks 领取待执行任务并设置租约：
//   - state=queued → running（trigger=claim，写 state_change 事件）；
//   - state=running 且 lease_until IS NULL（resume 或崩溃恢复/等待恢复后）→ 重新领取（写 claimed 事件，不改 state）。
//
// 同一会话同时至多一个执行中任务（running 且持有租约，ux_task_session_executing，ADR-201）：候选若同会话已有执行中任务则跳过；
// waiting_* / blocked / 待领取的 running 不阻塞同会话其他任务（同会话任务彼此可并行，只有回合执行串行）；
// 每用户活跃任务（running / waiting_*）达到 MaxPerUser 时跳过该用户其余候选（已 active 的 resume 任务本身不计入 others）。
// 候选按 priority DESC（用户对话 100 优先）、created_at ASC、id ASC 排序；过期任务（expires_at <= now）不领取。
func (s *Service) ClaimTasks(ctx context.Context, in ClaimTasksInput) ([]*Task, error) {
	if in.Limit <= 0 {
		in.Limit = 10
	}
	if in.Limit > 100 {
		in.Limit = 100
	}
	if in.Lease <= 0 {
		in.Lease = DefaultAgentLease
	}
	if in.MaxPerUser <= 0 {
		in.MaxPerUser = MaxActiveTasksPerUser
	}
	now := s.d.Now()
	lease := now.Add(in.Lease)
	claimed := []*Task{}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id FROM platform.agent_task t
WHERE (t.state = 'queued' OR (t.state = 'running' AND t.lease_until IS NULL))
  AND (t.expires_at IS NULL OR t.expires_at > $1)
  AND (t.retry_after IS NULL OR t.retry_after <= $1)
  AND NOT EXISTS (SELECT 1 FROM platform.agent_task a
                  WHERE a.session_id = t.session_id AND a.id <> t.id
                    AND a.state = 'running' AND a.lease_until IS NOT NULL)
  AND (t.parent_task_id IS NOT NULL OR t.priority >= $4 OR (SELECT count(*) FROM platform.agent_task r
       WHERE r.user_id = t.user_id AND r.id <> t.id AND r.parent_task_id IS NULL
         AND r.state IN ('running','waiting_user','waiting_approval','waiting_external')
         AND NOT (r.state = 'waiting_external' AND r.waiting_for->>'id' = 'timer')) < $2)
ORDER BY t.priority DESC, t.created_at ASC, t.id ASC
LIMIT $3
FOR UPDATE OF t SKIP LOCKED`, now, in.MaxPerUser, in.Limit, AgentTurnPriority)
		if err != nil {
			return fmt.Errorf("选择可领取任务: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("读取可领取任务: %w", err)
		}
		// 先加载本批候选，按 user_id 排序后**统一**获取事务级 advisory lock，再进入迁移/保存点阶段：
		// 避免两个 worker 的候选批次覆盖相同用户但顺序相反时反向取锁形成死锁（多用户交叉领取）。
		// advisory lock 仅保护领取计数决策，不用于跨 worker 的会话串行。
		tasks := make([]*Task, 0, len(ids))
		userSet := map[uuid.UUID]struct{}{}
		for _, id := range ids {
			task, err := s.loadTaskTx(ctx, tx, id, false) // SELECT 已加行锁
			if err != nil {
				var ce *contract.Error
				if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
					continue
				}
				if isTaskCorrupt(err) { // 损坏的任务隔离为 failed，不让整个领取事务失败（ADR-319）
					if qerr := s.quarantineCorruptTaskTx(ctx, tx, id, err); qerr != nil {
						return qerr
					}
					continue
				}
				return err
			}
			if task.ExpiresAt != nil && !task.ExpiresAt.After(now) {
				continue
			}
			tasks = append(tasks, task)
			userSet[task.UserID] = struct{}{}
		}
		users := make([]uuid.UUID, 0, len(userSet))
		for uid := range userSet {
			users = append(users, uid)
		}
		sort.Slice(users, func(i, j int) bool { return users[i].String() < users[j].String() })
		for _, uid := range users {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent:user:"+uid.String()); err != nil {
				return fmt.Errorf("锁定用户领取计数: %w", err)
			}
		}
		for _, task := range tasks {
			// 每用户上限：其他活跃任务（running / waiting_*）数必须小于 MaxPerUser（resume 任务自身不计入 others）。
			// 子任务（ADR-469）不占员工的并行名额，也不计入其他任务的名额；由主任务一次最多派 5 个约束。
			// 用户对话任务另有独立名额（ADR-473），后台任务占满时也能在本周期领取。
			if !isAgentSubtask(task) {
				free, err := userSlotFreeTx(ctx, tx, task.UserID, task.ID, isAgentTurn(task), in.MaxPerUser)
				if err != nil {
					return err
				}
				if !free {
					continue
				}
			}
			// 同会话只串行执行中任务：本批内先领取的同会话候选也会被看到（同一事务）；SELECT 时已过滤，这里复核。
			var busy bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.agent_task
WHERE session_id = $1 AND id <> $2 AND state = 'running' AND lease_until IS NOT NULL)`, task.SessionID, task.ID).Scan(&busy); err != nil {
				return fmt.Errorf("检查同会话执行中任务: %w", err)
			}
			if busy {
				continue
			}
			switch {
			case task.State == TaskQueued:
				// 同会话并发领取时，ux_task_session_executing 唯一冲突会让整个事务 abort；用 SAVEPOINT 包住单条
				// 迁移，冲突时回滚到保存点后跳过该候选，不打断整批领取。
				if _, err := tx.Exec(ctx, `SAVEPOINT claim_task`); err != nil {
					return fmt.Errorf("创建领取保存点: %w", err)
				}
				updated, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
					TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease,
				}, nil)
				if err != nil {
					if _, rerr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT claim_task`); rerr != nil {
						return fmt.Errorf("回滚领取保存点: %w", rerr)
					}
					if _, rerr := tx.Exec(ctx, `RELEASE SAVEPOINT claim_task`); rerr != nil {
						return fmt.Errorf("释放领取保存点: %w", rerr)
					}
					var ce *contract.Error
					if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
						continue
					}
					return err
				}
				if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT claim_task`); err != nil {
					return fmt.Errorf("释放领取保存点: %w", err)
				}
				claimed = append(claimed, updated)
			case task.State == TaskRunning && task.LeaseUntil == nil:
				// resume/恢复后的待领取任务：只领取租约，不改状态。另一 worker 并发领取同会话任务时唯一冲突用保存点隔离后跳过。
				if _, err := tx.Exec(ctx, `SAVEPOINT claim_resume`); err != nil {
					return fmt.Errorf("创建领取保存点: %w", err)
				}
				if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET lease_until = $2, heartbeat_at = $3,
 updated_at = GREATEST(updated_at, $3) WHERE id = $1 AND state = 'running' AND lease_until IS NULL`, task.ID, lease, now); err != nil {
					if _, rerr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT claim_resume`); rerr != nil {
						return fmt.Errorf("回滚领取保存点: %w", rerr)
					}
					if _, rerr := tx.Exec(ctx, `RELEASE SAVEPOINT claim_resume`); rerr != nil {
						return fmt.Errorf("释放领取保存点: %w", rerr)
					}
					var ce *contract.Error
					if errors.As(mapTaskUniqueViolation(err), &ce) && ce.Code == contract.CodeConflict {
						continue
					}
					return fmt.Errorf("领取待继续任务: %w", err)
				}
				if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT claim_resume`); err != nil {
					return fmt.Errorf("释放领取保存点: %w", err)
				}
				if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventClaimed, map[string]any{
					"from": TaskRunning, "to": TaskRunning, "trigger": "claim", "leaseUntil": lease,
				}, now); err != nil {
					return err
				}
				updated, err := s.loadTaskTx(ctx, tx, task.ID, false)
				if err != nil {
					return err
				}
				claimed = append(claimed, updated)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// HeartbeatTask 续租并刷新心跳（第 20.3.6 节）：仅已领取（lease_until 非空且未过期）的 running 任务可续约；
// 租约已过期或未领取返回 conflict（调度器应停止执行并交由恢复/重新领取）。
func (s *Service) HeartbeatTask(ctx context.Context, taskID uuid.UUID, lease time.Duration) (*Task, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if lease <= 0 {
		lease = DefaultAgentLease
	}
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		// 在锁内取时：等待行锁可能跨过租约到期，不能按锁外旧时间续租。
		now := s.d.Now()
		until := now.Add(lease)
		if task.State != TaskRunning {
			return contract.Errorf(contract.CodeConflict, "仅 running 任务可续约（当前 %s）", task.State)
		}
		if task.LeaseUntil == nil {
			return contract.Errorf(contract.CodeConflict, "任务尚未被领取（无租约）")
		}
		if !task.LeaseUntil.After(now) {
			return contract.Errorf(contract.CodeConflict, "任务租约已过期，不能续约")
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET lease_until = $2, heartbeat_at = $3,
 updated_at = GREATEST(updated_at, $3) WHERE id = $1`, taskID, until, now); err != nil {
			return fmt.Errorf("续租任务: %w", err)
		}
		out, err = s.loadTaskTx(ctx, tx, taskID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MarkStalledTasks 把心跳超过 AgentStalledAfter 的 running 任务转 blocked(stalled)（第 20.3.4 节）。
// 只处理已领取且租约尚未过期的任务（lease_until > now）；lease NULL 的待领取任务由 ClaimTasks 处理，
// 租约已过期的孤儿由 RecoverOrphanTasks 处理（避免抢走 incomplete_effect 语义）。
// 每个任务在独立事务的行锁下复核 state/lease/heartbeat 后再迁移（防止扫描后心跳刷新/恢复/重新领取的竞态）。
func (s *Service) MarkStalledTasks(ctx context.Context, limit int) ([]uuid.UUID, error) {
	if limit <= 0 {
		limit = defaultOrphanScan
	}
	if limit > maxOrphanScan {
		limit = maxOrphanScan
	}
	now := s.d.Now()
	cutoff := now.Add(-AgentStalledAfter)
	ids := []uuid.UUID{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.agent_task
WHERE state = 'running' AND lease_until IS NOT NULL AND lease_until > $1
  AND heartbeat_at IS NOT NULL AND heartbeat_at < $2
ORDER BY heartbeat_at ASC, id ASC LIMIT $3`, now, cutoff, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("扫描心跳超时任务: %w", err)
	}
	mark := []uuid.UUID{}
	var errs []error
	for _, id := range ids {
		switched := false
		err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			task, err := s.loadTaskTx(ctx, tx, id, true)
			if err != nil {
				var ce *contract.Error
				if errors.As(err, &ce) && (ce.Code == contract.CodeNotFound || ce.Code == contract.CodeConflict) {
					return nil
				}
				return err
			}
			now2 := s.d.Now()
			cutoff2 := now2.Add(-AgentStalledAfter)
			if task.State != TaskRunning || task.LeaseUntil == nil || !task.LeaseUntil.After(now2) ||
				task.HeartbeatAt == nil || !task.HeartbeatAt.Before(cutoff2) {
				return nil
			}
			if _, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
				TaskID: id, To: TaskBlocked, Trigger: TriggerStalled,
				Err: &TaskError{Reason: ReasonStalled},
			}, nil); err != nil {
				var ce *contract.Error
				if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
					return nil
				}
				return err
			}
			switched = true
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return mark, ctx.Err()
			}
			if ierr := s.maintenanceItemErr(ctx, id, "标记心跳超时任务", err); ierr != nil {
				errs = append(errs, ierr)
			}
			continue
		}
		if switched {
			mark = append(mark, id)
		}
	}
	return mark, errors.Join(errs...)
}

// ExpireWaitingTasks 把 waiting_* 到期的任务转 blocked(timeout)（第 20.3.4 节等待 TTL）。
// 扫描后在每个任务的行锁下复核仍是同一等待且已到期（防止扫描后已被唤醒/重新等待新 TTL 的竞态）。
// 等审批流（type = approval）到期时先以 approval_expired 回灌模型、任务回 running，并以系统身份撤回审批实例（ADR-296）；
// 回灌失败退回 blocked(timeout)。
func (s *Service) ExpireWaitingTasks(ctx context.Context, limit int) ([]uuid.UUID, error) {
	ids, err := s.ExpiredWaitingTaskIDs(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := []uuid.UUID{}
	var errs []error
	for _, id := range ids {
		res, err := s.expireWaitingTask(ctx, id, true)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if ierr := s.maintenanceItemErr(ctx, id, "处理等待到期任务", err); ierr != nil {
				errs = append(errs, ierr)
			}
			continue
		}
		if res.approval != nil {
			ap := res.approval
			if rerr := s.ResumeAgentApprovalOutcome(ctx, ap.instanceID, "expired"); rerr != nil && s.d.Logger != nil {
				s.d.Logger.Warn("审批过期回灌失败，任务转暂停", "taskId", id.String(), "error", rerr)
			}
			// 回灌未生效（任务仍等待同一审批）：退回原行为转 blocked(timeout)。
			if cur, gerr := s.GetTask(ctx, id); gerr == nil && cur.State == TaskWaitingApproval && cur.WaitingFor != nil && cur.WaitingFor.ID == ap.instanceID.String() {
				if res, err = s.expireWaitingTask(ctx, id, false); err != nil {
					if ierr := s.maintenanceItemErr(ctx, id, "处理等待到期任务", err); ierr != nil {
						errs = append(errs, ierr)
					}
					continue
				}
			} else {
				res.expired = true
			}
			s.withdrawExpiredApproval(ctx, id, ap.app, ap.instanceID)
		}
		if res.expired {
			out = append(out, id)
		}
		if res.killShellJob != uuid.Nil {
			s.killAgentShellJob(ctx, res.killShellJob, "等待命令超时")
		}
	}
	return out, errors.Join(errs...)
}

type expiredApprovalWait struct {
	instanceID uuid.UUID
	app        string
}

type expireWaitingResult struct {
	expired      bool
	killShellJob uuid.UUID            // 非零：等待的后台命令已超时，提交后终止
	approval     *expiredApprovalWait // 非 nil：到期的是审批流等待，交给调用方回灌 + 撤回（未迁移）
}

// expireWaitingTask 在行锁下复核并处理单个到期等待；resumeApproval=true 时审批流等待不迁移、返回给调用方回灌。
func (s *Service) expireWaitingTask(ctx context.Context, id uuid.UUID, resumeApproval bool) (expireWaitingResult, error) {
	var res expireWaitingResult
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, id, true)
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && (ce.Code == contract.CodeNotFound || ce.Code == contract.CodeConflict) {
				return nil
			}
			return err
		}
		now := s.d.Now()
		if !task.State.IsWaiting() || task.WaitingFor == nil {
			return nil
		}
		confirmDone, isConfirmation := false, false
		var confID uuid.UUID // 等待的确认 ID（等待对象 ID 是合法 uuid 时）
		if task.State == TaskWaitingApproval && (task.WaitingFor.Type == WaitingApproval || task.WaitingFor.Type == WaitingConfirmation) {
			var status string
			var expires time.Time
			// 等待对象 ID 不是 uuid（例如审批实例以外的标识）时没有对应的确认；按主键查询（ADR-526）。
			qerr := pgx.ErrNoRows
			if id, perr := uuid.Parse(task.WaitingFor.ID); perr == nil {
				confID = id
				qerr = tx.QueryRow(ctx, `SELECT status, expires_at FROM platform.pending_confirmation WHERE id = $1`, confID).Scan(&status, &expires)
			}
			isConfirmation = qerr == nil || task.WaitingFor.Type == WaitingConfirmation
			if qerr == nil && (status == "rejected" || status == "expired" || status == "failed" || !expires.After(now)) {
				// 确认未被允许（拒绝/过期/执行失败）或已过期：任务不再等待，转 blocked(timeout) 并给出业务提示。
				confirmDone = true
			}
		}
		if task.WaitingFor.ExpiresAt.After(now) && !confirmDone {
			return nil
		}
		// 定时唤醒（wait_until，ADR-473）到点不是超时：追加【定时唤醒】并回到 running 等待领取。
		if isTimerWait(task) {
			return s.wakeTimerTaskTx(ctx, tx, task)
		}
		// 等后台命令超过 TTL：任务照常转 blocked(timeout)，提交后终止命令（E3，ADR-473）。
		shellJob, waitsShell := agentShellWaitJob(task)
		if resumeApproval && task.State == TaskWaitingApproval && task.WaitingFor.Type == WaitingApproval && !isConfirmation {
			if inst, perr := uuid.Parse(task.WaitingFor.ID); perr == nil {
				app, aerr := s.waitingApprovalAppTx(ctx, tx, task.ID)
				if aerr != nil {
					return aerr
				}
				res.approval = &expiredApprovalWait{instanceID: inst, app: app}
				return nil
			}
		}
		if confirmDone {
			// 同步把仍 pending 的确认置为 expired（确认列表/审计口径一致；已 rejected/failed 保持不变）。
			// confirmDone 只在上面按 uuid 查到确认时为 true，confID 已解析
			if _, uerr := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = 'expired'
WHERE id = $1 AND status = 'pending'`, confID); uerr != nil {
				return fmt.Errorf("使过期确认失效: %w", uerr)
			}
		}
		terr := &TaskError{Reason: ReasonTimeout}
		if confirmDone {
			terr = &TaskError{Reason: ReasonTimeout, Message: "确认已过期或未通过，任务已暂停；请重新发起"}
		}
		if _, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
			TaskID: id, To: TaskBlocked, Trigger: TriggerTimeout,
			Err: terr,
		}, nil); err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
				return nil
			}
			return err
		}
		res.expired = true
		if waitsShell {
			res.killShellJob = shellJob
		}
		return nil
	})
	return res, err
}

// RecoverOrphanTasks 批量恢复租约过期的孤儿任务（第 20.3.9 节，RecoverOrphanTask 的批量入口）。
// 并发下任务可能已被其他 worker 恢复：conflict 跳过；其他错误返回。
func (s *Service) RecoverOrphanTasks(ctx context.Context, limit int) ([]*OrphanRecoveryResult, error) {
	ids, err := s.OrphanTaskIDs(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := []*OrphanRecoveryResult{}
	var errs []error
	for _, id := range ids {
		rec, err := s.RecoverOrphanTask(ctx, id, nil)
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
				continue
			}
			if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
				continue
			}
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if ierr := s.maintenanceItemErr(ctx, id, "恢复孤儿任务", err); ierr != nil {
				errs = append(errs, ierr)
			}
			continue
		}
		out = append(out, rec)
	}
	return out, errors.Join(errs...)
}

// userSlotFreeTx 判定用户是否还有执行名额（第 20.3.6 节，ADR-473）：其他活跃主任务少于 maxPerUser 即可；
// 用户对话任务（isTurn）在名额被占满时另有 MaxActiveTurnsPerUser 个独立名额（其他活跃对话任务少于它即可），
// 后台任务（定时任务等，priority < AgentTurnPriority）不能占用这个名额。调用方须已持有每用户 advisory 锁。
func userSlotFreeTx(ctx context.Context, tx pgx.Tx, userID, exclude uuid.UUID, isTurn bool, maxPerUser int) (bool, error) {
	var all, turns int
	if err := tx.QueryRow(ctx, schedQ("user_active_counts"), userID, exclude, AgentTurnPriority).Scan(&all, &turns); err != nil {
		return false, fmt.Errorf("统计用户活跃任务: %w", err)
	}
	if all < maxPerUser {
		return true, nil
	}
	return isTurn && turns < MaxActiveTurnsPerUser, nil
}

// isAgentTurn 报告任务是否为用户发起的对话任务（占用对话独立名额）。
func isAgentTurn(t *Task) bool { return t.ParentTaskID == nil && t.Priority >= AgentTurnPriority }
