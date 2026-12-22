package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 状态迁移 ----

// touchTaskTx 刷新任务的 updated_at（只前进不后退）。
func (s *Service) touchTaskTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET updated_at = GREATEST(updated_at, $2) WHERE id = $1`, taskID, at)
	return err
}

// TransitionTask 执行一次经纯状态机校验的状态迁移（第 20.3.4 节），并在同一事务写 state_change 事件。
// 非法迁移返回 conflict 且不改动任务；终态上的任何迁移都返回 conflict。
func (s *Service) TransitionTask(ctx context.Context, in TransitionTaskInput) (*Task, error) {
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return err
		}
		out, err = s.transitionTaskTx(ctx, tx, task, in, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// transitionTaskTx 在已锁定任务行的事务内校验并应用迁移、写事件、返回更新后的任务。
// extra 仅用于 resume 事件附加恢复点字段（checkpointTurnSeq / resumeFromTurn / restarted）。
func (s *Service) transitionTaskTx(ctx context.Context, tx pgx.Tx, task *Task, in TransitionTaskInput, extra *taskStateChangePayload) (*Task, error) {
	at := s.d.Now()
	in.TaskID = task.ID
	var waiting *WaitingFor
	if in.Waiting != nil {
		if in.To.IsWaiting() {
			w, err := NormalizeWaitingFor(in.Waiting, at)
			if err != nil {
				return nil, err
			}
			waiting = &w
		} else {
			// 非 waiting 目标携带 waiting_for：不规整，直接交给 ValidateTransition 按非法迁移返回 conflict。
			waiting = in.Waiting
		}
	}
	if err := ValidateTransition(TransitionRequest{
		From: task.State, To: in.To, Trigger: in.Trigger, Waiting: waiting, Err: in.Err, Now: at,
	}); err != nil {
		return nil, err
	}

	// 确认/审批执行占位期间拒绝取消/超时/失败迁移（审计 H4-3 TOCTOU）：执行先占位则取消失败，取消先提交则执行不开始。
	if task.State == TaskWaitingApproval && in.To != TaskWaitingApproval &&
		(in.To == TaskBlocked || in.To == TaskCancelled || in.To == TaskFailed) {
		if ex := parseAgentExecuting(task.Used); ex != "" && agentExecutionFresh(ex, s.d.Now()) {
			return nil, contract.Errorf(contract.CodeConflict, "该任务的操作正在执行中，请稍后重试")
		}
	}

	// result / artifacts 只在 → done 时允许写入
	if (len(in.Result) > 0 || len(in.Artifacts) > 0) && in.To != TaskDone {
		return nil, validationf("result", reasonInvalid, "仅 done 迁移可设置 result / artifacts")
	}
	var resultArg, artifactsArg any
	if in.To == TaskDone {
		if len(in.Result) > 0 {
			if !json.Valid(in.Result) {
				return nil, validationf("result", reasonInvalid, "result 必须是合法 JSON")
			}
			resultArg = string(in.Result)
		}
		if len(in.Artifacts) > 0 {
			trimmed := bytes.TrimSpace(in.Artifacts)
			if !json.Valid(trimmed) || !bytes.HasPrefix(trimmed, []byte("[")) {
				return nil, validationf("artifacts", reasonInvalid, "artifacts 必须是 JSON 数组")
			}
			artifactsArg = string(in.Artifacts)
		}
	}

	// error 只在 blocked / failed 写入，并补业务语言说明（ADR-132）
	var evErr *TaskError
	var errArg any
	if in.Err != nil {
		e := *in.Err
		if e.Message == "" {
			e.Message = defaultTaskErrorMessage(e.Reason)
		}
		evErr = &e
		b, err := json.Marshal(e)
		if err != nil {
			return nil, fmt.Errorf("编码任务 error: %w", err)
		}
		errArg = string(b)
	}
	var waitArg any
	if waiting != nil {
		b, err := json.Marshal(waiting)
		if err != nil {
			return nil, fmt.Errorf("编码 waiting_for: %w", err)
		}
		waitArg = string(b)
	}

	var leaseArg, heartbeatArg any
	if in.To == TaskRunning {
		if in.LeaseUntil != nil {
			leaseArg = *in.LeaseUntil
		}
		heartbeatArg = at
	}
	sets := []string{"state = $2", "waiting_for = $3::jsonb", "error = $4::jsonb", "lease_until = $5", "heartbeat_at = $6", "updated_at = GREATEST(updated_at, $7)"}
	args := []any{task.ID, string(in.To), waitArg, errArg, leaseArg, heartbeatArg, at}
	if resultArg != nil {
		args = append(args, resultArg)
		sets = append(sets, fmt.Sprintf("result = $%d::jsonb", len(args)))
	}
	if artifactsArg != nil {
		args = append(args, artifactsArg)
		sets = append(sets, fmt.Sprintf("artifacts = $%d::jsonb", len(args)))
	}
	if in.To == TaskDone || in.To == TaskCancelled {
		// 正常完成或取消：连续出错计数随之清零（ADR-319）；与 worker 走哪条收尾分支无关
		sets = append(sets, "run_errors = 0", "retry_after = NULL")
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...); err != nil {
		mapped := mapTaskUniqueViolation(err)
		var ce *contract.Error
		if errors.As(mapped, &ce) {
			return nil, ce
		}
		return nil, fmt.Errorf("更新任务状态: %w", mapped)
	}

	// 任务进入终态：唤醒沙箱回收循环（ADR-316；是否回收由回收循环按占用复核，见 runtime_reclaim.go）。
	if in.To.IsTerminal() {
		s.kickRuntimeReclaim()
	}
	// 等审批流的任务进入终态：留撤回标记，由维护撤回仍在进行中的审批实例（ADR-296，agent_approval_withdraw.go）。
	if err := s.markApprovalWithdrawTx(ctx, tx, task, in.To); err != nil {
		return nil, err
	}
	// 离开 waiting_approval（取消/超时/失败/恢复等）时，使该任务冻结的待确认失效：避免任务已取消/阻塞后确认页仍执行副作用（审计 H4）。
	if task.State == TaskWaitingApproval && in.To != TaskWaitingApproval {
		if _, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = 'expired'
WHERE client_id = $1 AND status = 'pending'`, "agent:"+task.ID.String()); err != nil {
			return nil, fmt.Errorf("使任务待确认失效: %w", err)
		}
	}

	payload := &taskStateChangePayload{
		From: task.State, To: in.To, Trigger: in.Trigger, Actor: in.Actor, Reason: in.Reason,
		WaitingFor: waiting, Error: evErr,
	}
	if in.To == TaskDone && len(in.Result) > 0 {
		if obj := agentJSONObjectOrNil(in.Result); len(obj) > 0 {
			payload.Result = obj
		}
	}
	if payload.Reason == "" && evErr != nil {
		payload.Reason = evErr.Reason
	}
	payload.merge(extra)
	if _, err := s.appendTaskEventTx(ctx, tx, task.ID, TaskEventStateChange, payload, at); err != nil {
		return nil, err
	}
	// 子任务（ADR-469）不给员工发通知、不回微信：结论交回主任务，由主任务对员工说明。
	if !isAgentSubtask(task) {
		// 定时任务触发的任务：同事务更新运行记录，终态 / 阻塞改发 "定时任务「…」" 通知（agent_routine.go，ADR-255）
		if handled, err := s.routineTaskStateTx(ctx, tx, task, in.To, in.Trigger, evErr, in.Result, at); err != nil {
			return nil, err
		} else if !handled {
			if err := s.notifyTaskTransitionTx(ctx, tx, task, in.To, in.Trigger, waiting, evErr, at); err != nil { // agent_task_notify.go
				return nil, err
			}
		}
		if err := s.wechatTaskStateTx(ctx, tx, task, in.To, waiting, evErr, in.Result, at); err != nil { // 微信回复与提醒（agent_wechat_notify.go）
			return nil, err
		}
	}
	updated, err := s.loadTaskTx(ctx, tx, task.ID, false)
	if err != nil {
		return nil, err
	}
	if in.To.IsTerminal() { // 助理行为记录：任务结束的元数据（21.17.2，ADR-476）
		if err := recordTaskEndTx(ctx, tx, updated, at); err != nil {
			return nil, err
		}
	}
	// 多智能体（agent_subtask.go）：子任务结束时把结论交回主任务；主任务进入终态或阻塞时取消未结束的子任务（ADR-507）。
	if isAgentSubtask(updated) {
		if err := s.afterSubtaskStateTx(ctx, tx, updated); err != nil {
			return nil, err
		}
	} else if in.To.IsTerminal() || in.To == TaskBlocked {
		if err := s.cancelSubtasksTx(ctx, tx, updated); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

// notifyTaskStateTx 在任务进入 done / failed / blocked 时写一条站内通知（第 20.3.4 节，kind = 'agent_task'；实现见 agent_task_notify.go）。
func (s *Service) notifyTaskStateTx(ctx context.Context, tx pgx.Tx, task *Task, to TaskState, taskErr *TaskError, at time.Time) error {
	if handled, err := s.routineTaskStateTx(ctx, tx, task, to, "", taskErr, nil, at); err != nil || handled { // agent_routine.go
		return err
	}
	return s.notifyTaskTransitionTx(ctx, tx, task, to, "", nil, taskErr, at)
}

// cancelTaskTx 在已锁定任务行的事务内取消任务（任意非终态 → cancelled）；终态返回 conflict。
// 调用方必须在事务**提交后**调用 afterTaskCancelled（取消事务失败时不能先把命令杀掉，ADR-319）。
func (s *Service) cancelTaskTx(ctx context.Context, tx pgx.Tx, task *Task, actor *uuid.UUID) (*Task, error) {
	return s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
		TaskID: task.ID, To: TaskCancelled, Trigger: TriggerCancel, Actor: actor,
	}, nil)
}

// afterTaskCancelled 在取消事务提交后联动：取消本进程正在执行的 bash 沙箱命令，并唤醒本进程执行该任务的 worker
// 立即停止在途模型调用（其他实例由 agent_task_event 通知唤醒）。
func (s *Service) afterTaskCancelled(taskID uuid.UUID) {
	cancelAgentShellExec(taskID)
	s.cancelAgentShellJobs(context.Background(), taskID) // 后台命令（shell_exec，ADR-473）一并终止
	s.WakeAgentTaskEvents(taskID.String())
	s.agentMaybeAutoTitleAsync(context.Background(), taskID) // 被停止的对话也起标题（N5，ADR-372）
}
