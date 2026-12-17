package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Agent 调度可靠性（ADR-319）：
//   - 无法解码的任务行（数据损坏）在维护扫描与领取时被隔离为 failed(internal_error)，不再让整批扫描 / 整个领取事务失败；
//   - RunTask 返回错误（模型调用之前的确定性错误，如检查点 / used 解码失败、能力目录或 Skill 出错）按次计数并退避，
//     退避期内不领取；连续出错达到 agentMaxRunErrors 转 failed(internal_error)；正常返回时清零。

//go:embed agent_sched.sql
var agentSchedSQLText string

var agentSchedSQL = parseNamedSQL(agentSchedSQLText)

func schedQ(name string) string { return namedQ(agentSchedSQL, "agent_sched.sql", name) }

const (
	// ReasonInternalError 是任务因内部错误（数据损坏、连续执行出错）被停止时的 error.reason。
	ReasonInternalError = "internal_error"
	// agentMaxRunErrors 是任务连续执行出错的上限（达到后转 failed）。
	agentMaxRunErrors = 5
	// agentRunErrorBackoffMax 是执行出错后的最长退避。
	agentRunErrorBackoffMax = 5 * time.Minute

	agentCorruptTaskMessage  = "任务数据已损坏，无法继续执行；请重新发起"
	agentRunErrorTaskMessage = "任务连续多次执行出错，已停止；请重新发起，若反复出现请联系管理员"
)

// agentRunErrorBackoff[i] 是第 i+1 次连续出错后的退避时长。
var agentRunErrorBackoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, agentRunErrorBackoffMax}

func agentRunErrorDelay(n int) time.Duration {
	if n < 0 {
		n = 0
	}
	if n >= len(agentRunErrorBackoff) {
		return agentRunErrorBackoffMax
	}
	return agentRunErrorBackoff[n]
}

// taskCorruptError 表示任务行的 JSON 字段无法解码（数据损坏，重试也不会好）。
type taskCorruptError struct{ err error }

func (e *taskCorruptError) Error() string { return "任务数据损坏: " + e.err.Error() }
func (e *taskCorruptError) Unwrap() error { return e.err }

func isTaskCorrupt(err error) bool {
	var ce *taskCorruptError
	return errors.As(err, &ce)
}

// quarantineCorruptTaskTx 在调用方事务内把无法解码的任务转 failed(internal_error)（已是终态时不动）。
func (s *Service) quarantineCorruptTaskTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, cause error) error {
	now := s.d.Now()
	var st string
	err := tx.QueryRow(ctx, schedQ("task_quarantine"), id, ReasonInternalError, agentCorruptTaskMessage, now).Scan(&st)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("隔离损坏任务: %w", err)
	}
	if _, err := s.appendTaskEventTx(ctx, tx, id, TaskEventStateChange, map[string]any{
		"to": TaskFailed, "trigger": TriggerFail,
		"error": map[string]any{"reason": ReasonInternalError, "message": agentCorruptTaskMessage},
	}, now); err != nil {
		return err
	}
	if s.d.Logger != nil {
		s.d.Logger.Error("Agent 任务数据损坏，已转为失败", "taskId", id.String(), "err", cause)
	}
	return nil
}

// quarantineCorruptTask 以独立事务隔离损坏任务（维护扫描用）。
func (s *Service) quarantineCorruptTask(ctx context.Context, id uuid.UUID, cause error) {
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.quarantineCorruptTaskTx(ctx, tx, id, cause)
	})
	if err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("隔离损坏的 Agent 任务失败", "taskId", id.String(), "err", err)
	}
}

// maintenanceItemErr 处理维护扫描中单个任务的错误：损坏的任务隔离为 failed，其他错误返回给调用方汇总（不中断本批其余任务）。
func (s *Service) maintenanceItemErr(ctx context.Context, id uuid.UUID, what string, err error) error {
	if isTaskCorrupt(err) {
		s.quarantineCorruptTask(ctx, id, err)
		return nil
	}
	if s.d.Logger != nil {
		s.d.Logger.Warn("Agent 维护扫描单个任务失败", "what", what, "taskId", id.String(), "err", err)
	}
	return fmt.Errorf("%s（任务 %s）: %w", what, id, err)
}

// recordTaskRunError 记录一次执行出错（RunTask 返回非取消错误）：本 worker 仍持有租约时计数 +1 并按退避释放租约；
// 达到上限转 failed(internal_error)。返回 true 表示任务已转 failed。
func (s *Service) recordTaskRunError(ctx context.Context, taskID uuid.UUID, leaseUntil time.Time, cause error) (bool, error) {
	if leaseUntil.IsZero() {
		return false, nil
	}
	failed := false
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		err := tx.QueryRow(ctx, schedQ("task_run_error_lock"), taskID, leaseUntil).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // 租约已变化：任务已结束或被他人接管
		}
		if err != nil {
			return fmt.Errorf("读取任务出错次数: %w", err)
		}
		now := s.d.Now()
		if n+1 < agentMaxRunErrors {
			if _, err := tx.Exec(ctx, schedQ("task_run_error_backoff"), taskID, now.Add(agentRunErrorDelay(n)), now); err != nil {
				return fmt.Errorf("记录任务执行出错: %w", err)
			}
			return nil
		}
		task, err := s.loadTaskTx(ctx, tx, taskID, false)
		if err != nil {
			if isTaskCorrupt(err) {
				failed = true
				return s.quarantineCorruptTaskTx(ctx, tx, taskID, err)
			}
			return err
		}
		if _, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
			TaskID: taskID, To: TaskFailed, Trigger: TriggerFail,
			Err: &TaskError{Reason: ReasonInternalError, Message: agentRunErrorTaskMessage},
		}, nil); err != nil {
			return err
		}
		failed = true
		if s.d.Logger != nil {
			s.d.Logger.Error("Agent 任务连续执行出错，已转为失败", "taskId", taskID.String(), "err", cause)
		}
		return nil
	})
	return failed, err
}

// clearTaskRunErrors 在执行正常返回后清零连续出错计数（没有计数时不写）。
func (s *Service) clearTaskRunErrors(ctx context.Context, taskID uuid.UUID) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, schedQ("task_run_ok"), taskID)
		return err
	})
}
