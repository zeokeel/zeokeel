package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// KindApprovalTimeout 是审批任务到期处理（第 11.5.2 节第 8 条）。
const KindApprovalTimeout = "approval.timeout"

type approvalTimeoutPayload struct {
	App        string    `json:"app"`
	InstanceID uuid.UUID `json:"instance_id"`
	Step       string    `json:"step"`
}

func (e *Engine) enqueueApprovalTimeout(ctx context.Context, tx pgx.Tx, app string, id uuid.UUID, step string, due time.Time) error {
	b, _ := json.Marshal(approvalTimeoutPayload{App: app, InstanceID: id, Step: step})
	_, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindApprovalTimeout, AppKey: app, Payload: b, RunAt: due,
		UniqueKey: fmt.Sprintf("approval:%s:timeout:%s:%d", id, step, due.UnixMilli())})
	return err
}

// AddSigner 是 <app>.approval.add_signer：当前步骤的审批人在当前步骤之后插入一个临时步骤（第 11.5.2 节第 7 条）。
// mode 为 all（默认）或 any；临时步骤的审批人不能包含发起人。
func (e *Engine) AddSigner(ctx context.Context, p *contract.Principal, app string, taskID uuid.UUID, assignees []uuid.UUID, mode, comment string) error {
	if mode == "" {
		mode = "all"
	}
	if mode != "all" && mode != "any" {
		return contract.Errorf(contract.CodeInvalidInput, "mode 只能是 all 或 any")
	}
	return appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		instID, err := e.taskInstance(ctx, tx, n, taskID)
		if err != nil {
			return err
		}
		row, err := lockApproval(ctx, tx, n, instID)
		if err != nil {
			return err
		}
		t, err := getTask(ctx, tx, n, taskID)
		if err != nil {
			return err
		}
		if t.Assignee != p.UserID {
			return contract.Errorf(contract.CodeForbidden, "只有任务的审批人本人可以加签")
		}
		if row.Status != ApprovalRunning {
			return contract.Errorf(contract.CodeConflict, "审批实例已不在进行中（%s）", row.Status)
		}
		if t.Status != TaskPending || row.CurrentStep == nil || *row.CurrentStep != t.Step {
			return contract.Errorf(contract.CodeConflict, "该任务已处理")
		}
		var specs []AssigneeSpec
		seen := map[uuid.UUID]bool{}
		for _, a := range assignees {
			if a == row.InitiatorID {
				return contract.Errorf(contract.CodeInvalidInput, "不能加签发起人")
			}
			if a != uuid.Nil && !seen[a] {
				seen[a] = true
				specs = append(specs, AssigneeSpec{User: a.String()})
			}
		}
		if len(specs) == 0 {
			return contract.Errorf(contract.CodeInvalidInput, "至少指定一个加签人")
		}
		name := fmt.Sprintf("%s+%d", t.Step, len(row.Purpose.Inserted)+1)
		row.Purpose.Inserted = append(row.Purpose.Inserted, insertedStep{After: t.Step,
			Step: ApprovalStepDef{Name: name, Title: "加签", Assignees: specs, Mode: mode}})
		b, _ := json.Marshal(row.Purpose)
		if _, err := tx.Exec(ctx, sqlq("approval_set_purpose", n), row.ID, b); err != nil {
			return err
		}
		e.audit(ctx, tx, n, row, "approval.add_signer", map[string]any{"step": name, "by": p.UserID.String(), "assignees": len(specs), "comment": comment})
		return nil
	})
}

func (e *Engine) capAddSigner(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			TaskID    uuid.UUID `json:"taskId"`
			Assignees []uuid.UUID
			Mode      string
			Comment   string
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.AddSigner(ctx, c.Principal, app, in.TaskID, in.Assignees, in.Mode, in.Comment); err != nil {
			return nil, err
		}
		return e.instanceStatus(ctx, app, c.Principal, in.TaskID, true)
	}
}

// handleApprovalTimeout 按 timeout.action 处理当前步骤中已到期的待办任务（第 11.5.2 节第 8 条）。
// 实例已结束、已离开该步骤或任务已处理时为空操作（任务可重放）。
func (e *Engine) handleApprovalTimeout(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p approvalTimeoutPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	var rejected *approvalRow // 超时自动拒绝且实例因此结束：提交后回调 ApprovalFinished（ADR-296）
	err := appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		row, err := lockApproval(ctx, tx, n, p.InstanceID)
		if err != nil {
			if contract.AsError(err).Code == contract.CodeNotFound {
				return nil
			}
			return err
		}
		if row.Status != ApprovalRunning || row.CurrentStep == nil || *row.CurrentStep != p.Step {
			return nil
		}
		defs, err := e.d.Defs.Version(ctx, p.App, row.DSLVersion)
		if err != nil {
			return err
		}
		def := e.approvalDef(defs, row)
		if def == nil || def.Timeout == nil {
			return nil
		}
		now := e.d.Now()
		rows, err := tx.Query(ctx, sqlq("task_overdue", n), row.ID, p.Step, now)
		if err != nil {
			return err
		}
		list, err := scanTasks(rows)
		if err != nil || len(list) == 0 {
			return err
		}
		overdue := make([]*taskRow, len(list))
		for i := range list {
			overdue[i] = &list[i]
		}
		idx := stepIndex(effectiveSteps(def, row), p.Step)
		// 以下各分支都会改变到期任务（决定、清除到期时间或转交），同一事务同步一次待办
		if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
			return err
		}
		switch def.Timeout.Action {
		case "auto_approve", "auto_reject":
			status, comment := TaskApproved, "超时自动通过"
			if def.Timeout.Action == "auto_reject" {
				status, comment = TaskRejected, "超时自动拒绝"
			}
			for _, t := range overdue {
				if _, err := tx.Exec(ctx, sqlq("task_decide", n), t.ID, status, comment, now); err != nil {
					return err
				}
			}
			e.audit(ctx, tx, n, row, "approval.timeout", map[string]any{"step": p.Step, "action": def.Timeout.Action, "tasks": len(overdue)})
			if status == TaskRejected {
				if err := e.reject(ctx, tx, n, defs, def, row, idx); err != nil {
					return err
				}
				if row.Status == ApprovalRejected {
					rejected = row
				}
				return nil
			}
			if _, err := tx.Exec(ctx, sqlq("task_cancel_step", n), row.ID, p.Step); err != nil {
				return err
			}
			return e.enterStep(ctx, tx, n, defs, def, row, idx+1, 1)
		case "remind":
			var users []uuid.UUID
			for _, t := range overdue {
				users = append(users, t.Assignee)
				if _, err := tx.Exec(ctx, sqlq("task_clear_due", n), t.ID); err != nil {
					return err
				}
			}
			return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: users, Kind: NotifyApproval, Title: "审批已超时，请尽快处理：" + def.Title,
				Link: approvalLink(n.Ref, row.ID), Email: true}, fmt.Sprintf("approval:%s:remind:%s:%s", row.ID, p.Step, overdue[0].ID))
		case "escalate":
			return e.escalate(ctx, tx, n, def, row, overdue, now)
		}
		return nil
	})
	if err == nil && rejected != nil {
		e.notifyApprovalFinished(ctx, p.App, rejected.ID, rejected.Status)
	}
	return queue.Outcome{}, err
}

// escalate 把到期任务转交给审批人的直属上级；没有上级（或上级是发起人）时通知应用管理员。
func (e *Engine) escalate(ctx context.Context, tx pgx.Tx, n store.AppNames, def *ApprovalDef, row *approvalRow, overdue []*taskRow, now time.Time) error {
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return err
	}
	var noManager []uuid.UUID
	for _, t := range overdue {
		var mgr uuid.UUID
		ok := false
		if e.d.Directory != nil {
			var err error
			if mgr, ok, err = e.d.Directory.ManagerOf(ctx, t.Assignee); err != nil {
				return err
			}
		}
		if !ok || mgr == row.InitiatorID || mgr == t.Assignee {
			noManager = append(noManager, t.Assignee)
			if _, err := tx.Exec(ctx, sqlq("task_clear_due", n), t.ID); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, sqlq("task_decide", n), t.ID, TaskTransferred, "超时升级", now); err != nil {
			return err
		}
		if err := e.createTasks(ctx, tx, n, def, row, t.Step, t.Branch, []uuid.UUID{mgr}); err != nil {
			return err
		}
	}
	if len(noManager) == 0 {
		return nil
	}
	admins, err := e.appAdmins(ctx, n.Ref)
	if err != nil {
		return err
	}
	return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: admins, Kind: NotifyApproval, Title: "审批超时且无法升级：" + def.Title,
		Link: approvalLink(n.Ref, row.ID), Email: true}, fmt.Sprintf("approval:%s:escalate:%s", row.ID, overdue[0].ID))
}
