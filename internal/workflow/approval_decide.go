package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 决定、撤回、转交、重新指定 ----

type taskRow struct {
	ID         uuid.UUID
	InstanceID uuid.UUID
	Step       string
	Assignee   uuid.UUID
	Status     string
	Comment    *string
	DecidedAt  *time.Time
	CreatedAt  time.Time
	DueAt      *time.Time
	// SubstitutedFor：测试环境中原审批人不是成员、任务改派给发起人时为原审批人（第 6.20.4 节）。
	SubstitutedFor *uuid.UUID
	// M3（ADR-072～075）。
	Branch        string     // 并行分支名；非并行步骤为空
	Kind          string     // approve | cc
	DelegatedFrom *uuid.UUID // 委托：原审批人
	FieldValues   map[string]any
	ReadAt        *time.Time // 抄送已读
	SupersededAt  *time.Time // 被退回或重新进入步骤而作废
}

// taskFields 返回与查询列顺序一致的扫描目标（task_get、task_list 等）。
func (t *taskRow) fields(fv *[]byte) []any {
	return []any{&t.ID, &t.InstanceID, &t.Step, &t.Assignee, &t.Status, &t.Comment, &t.DecidedAt, &t.CreatedAt, &t.DueAt, &t.SubstitutedFor,
		&t.Branch, &t.Kind, &t.DelegatedFrom, fv, &t.ReadAt, &t.SupersededAt}
}

func scanTask(row pgx.Row) (*taskRow, error) {
	var t taskRow
	var fv []byte
	if err := row.Scan(t.fields(&fv)...); err != nil {
		return nil, err
	}
	if len(fv) > 0 {
		_ = json.Unmarshal(fv, &t.FieldValues)
	}
	return &t, nil
}

func scanTasks(rows pgx.Rows) ([]taskRow, error) {
	defer rows.Close()
	var out []taskRow
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (e *Engine) taskInstance(ctx context.Context, tx pgx.Tx, n store.AppNames, taskID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, sqlq("task_instance", n), taskID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, contract.Errorf(contract.CodeNotFound, "审批任务不存在")
	}
	return id, err
}

func getTask(ctx context.Context, tx pgx.Tx, n store.AppNames, taskID uuid.UUID) (*taskRow, error) {
	t, err := scanTask(tx.QueryRow(ctx, sqlq("task_get", n), taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "审批任务不存在")
	}
	return t, err
}

// Decide 是 <app>.approval.decide（第 11.5.2 节第 3 条）：先锁实例，再更新任务并判定本步是否完成。
func (e *Engine) Decide(ctx context.Context, p *contract.Principal, app string, taskID uuid.UUID, approve bool, comment string) error {
	return e.DecideWith(ctx, p, app, DecideInput{TaskID: taskID, Approve: approve, Comment: comment})
}

// DecideInput 是审批决定的参数；FieldValues 是审批人同意时填写的字段（步骤的 editableFields，ADR-073）。
type DecideInput struct {
	TaskID      uuid.UUID
	Approve     bool
	Comment     string
	FieldValues map[string]any
}

// ApproverFields 是审批人同意时填写的字段值（ADR-073）。
type ApproverFields struct {
	App      string
	ObjectID string
	RecordID uuid.UUID
	Actor    uuid.UUID // 审批人：updated_by 与历史操作人
	Values   map[string]any
	// Claim 在写入事务中、修改记录之前调用：在同一事务中完成审批决定；返回错误时整个事务回滚。
	Claim func(ctx context.Context, tx pgx.Tx) (bool, error)
}

// ApproverFieldsWriter 以审批写入身份经写入管道修改记录的指定字段（跳过权限与审批锁，只写给定字段）。
// 由 data 实现，与 ApprovedTransitionRunner 同一注入边（第 3.3 节）；Deps.Transitions 实现它时启用审批人填写字段。
type ApproverFieldsWriter interface {
	ApplyApproverFields(ctx context.Context, f ApproverFields) error
}

// DecideWith 是带填写字段的审批决定。有填写字段时，字段写入与审批决定在同一事务中提交。
func (e *Engine) DecideWith(ctx context.Context, p *contract.Principal, app string, in DecideInput) error {
	if !in.Approve || len(in.FieldValues) == 0 {
		in.FieldValues = nil
		var finished *approvalRow
		err := appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			row, err := e.decideTx(ctx, tx, n, p, app, in)
			if err == nil && row != nil && (row.Status == ApprovalRejected || row.Status == ApprovalWithdrawn) {
				finished = row
			}
			return err
		})
		if err == nil && finished != nil {
			e.notifyApprovalFinished(ctx, app, finished.ID, finished.Status)
		}
		return err
	}
	w, ok := e.d.Transitions.(ApproverFieldsWriter)
	if !ok {
		return contract.Errorf(contract.CodeUnavailable, "审批人填写字段不可用")
	}
	// 先在只读事务中取得记录，写入事务中再完整校验并决定
	var obj string
	var rec uuid.UUID
	var finished *approvalRow
	err := e.readApp(ctx, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		instID, err := e.taskInstance(ctx, tx, n, in.TaskID)
		if err != nil {
			return err
		}
		row, err := scanApproval(tx.QueryRow(ctx, sqlq("approval_get", n), instID))
		if err != nil {
			return err
		}
		if row.ObjectID == nil || row.RecordID == nil {
			return contract.Errorf(contract.CodeInvalidInput, "该审批没有关联记录，不能填写字段")
		}
		obj, rec = *row.ObjectID, *row.RecordID
		return nil
	})
	if err != nil {
		return err
	}
	err = w.ApplyApproverFields(ctx, ApproverFields{App: app, ObjectID: obj, RecordID: rec, Actor: p.UserID, Values: in.FieldValues,
		Claim: func(ctx context.Context, tx pgx.Tx) (bool, error) {
			n, err := store.AppNamesFor(app)
			if err != nil {
				return false, err
			}
			row, err := e.decideTx(ctx, tx, n, p, app, in)
			if err != nil {
				return false, err
			}
			if row != nil && (row.Status == ApprovalRejected || row.Status == ApprovalWithdrawn) {
				finished = row
			}
			return true, nil
		}})
	if err == nil && finished != nil {
		e.notifyApprovalFinished(ctx, app, finished.ID, finished.Status)
	}
	return err
}

// notifyApprovalFinished 在审批实例以 rejected/withdrawn 结束后回调注入钩子（事务提交后；失败不影响审批结果）。
func (e *Engine) notifyApprovalFinished(ctx context.Context, app string, instanceID uuid.UUID, status string) {
	if e.d.ApprovalFinished == nil {
		return
	}
	e.d.ApprovalFinished(ctx, app, instanceID, status)
}

// decideTx 在事务 tx 中执行审批决定。
func (e *Engine) decideTx(ctx context.Context, tx pgx.Tx, n store.AppNames, p *contract.Principal, app string, in DecideInput) (*approvalRow, error) {
	instID, err := e.taskInstance(ctx, tx, n, in.TaskID)
	if err != nil {
		return nil, err
	}
	row, err := lockApproval(ctx, tx, n, instID)
	if err != nil {
		return nil, err
	}
	t, err := getTask(ctx, tx, n, in.TaskID)
	if err != nil {
		return nil, err
	}
	if t.Assignee != p.UserID {
		return nil, contract.Errorf(contract.CodeForbidden, "只有任务的审批人本人可以决定")
	}
	if t.Kind == TaskKindCC {
		return nil, contract.Errorf(contract.CodeInvalidInput, "抄送无需审批")
	}
	if row.Status != ApprovalRunning {
		return nil, contract.Errorf(contract.CodeConflict, "审批实例已不在进行中（%s）", row.Status)
	}
	if t.Status != TaskPending {
		return nil, contract.Errorf(contract.CodeConflict, "该任务已处理")
	}
	if row.CurrentStep == nil || *row.CurrentStep != t.Step {
		return nil, contract.Errorf(contract.CodeConflict, "该任务不属于当前步骤")
	}
	defs, err := e.d.Defs.Version(ctx, app, row.DSLVersion)
	if err != nil {
		return nil, err
	}
	def := e.approvalDef(defs, row)
	if def == nil {
		return nil, fmt.Errorf("审批定义 %s 不存在", row.ApprovalID)
	}
	steps := effectiveSteps(def, row)
	idx := stepIndex(steps, t.Step)
	var s ApprovalStepDef
	if idx >= 0 {
		s = steps[idx]
	} else {
		s = ApprovalStepDef{Name: t.Step, Mode: "single", Join: "all"}
	}
	if in.Approve {
		if err := checkApproverFields(s, in.FieldValues); err != nil {
			return nil, err
		}
	}
	status := TaskRejected
	if in.Approve {
		status = TaskApproved
	}
	if _, err := tx.Exec(ctx, sqlq("task_decide", n), in.TaskID, status, nullStr(in.Comment), e.d.Now()); err != nil {
		return nil, err
	}
	// 本实例之后的任务变更（取消分支 / 步骤、进入下一步、结束）都在同一事务中，同步一次即可
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return nil, err
	}
	if len(in.FieldValues) > 0 {
		b, _ := json.Marshal(in.FieldValues)
		if _, err := tx.Exec(ctx, sqlq("task_set_fields", n), in.TaskID, b); err != nil {
			return nil, err
		}
	}
	if !in.Approve {
		return row, e.reject(ctx, tx, n, defs, def, row, idx)
	}
	rows, err := tx.Query(ctx, sqlq("task_step_tasks", n), row.ID, t.Step)
	if err != nil {
		return nil, err
	}
	tasks, err := scanTasks(rows)
	if err != nil {
		return nil, err
	}
	o := stepOutcome(s, tasks)
	if o.rejected {
		return row, e.reject(ctx, tx, n, defs, def, row, idx)
	}
	for _, b := range o.branchDone {
		if _, err := tx.Exec(ctx, sqlq("task_cancel_branch", n), row.ID, t.Step, b); err != nil {
			return nil, err
		}
	}
	if !o.done {
		return row, nil
	}
	if _, err := tx.Exec(ctx, sqlq("task_cancel_step", n), row.ID, t.Step); err != nil {
		return nil, err
	}
	return row, e.enterStep(ctx, tx, n, defs, def, row, idx+1, 1)
}

// checkApproverFields 校验审批人填写的字段：只能是步骤的 editableFields，approverRequired 必须给出非空值。
func checkApproverFields(s ApprovalStepDef, values map[string]any) error {
	for k := range values {
		if !slices.Contains(s.EditableFields, k) {
			return contract.Errorf(contract.CodeInvalidInput, "该步骤不能填写字段 %s", k)
		}
	}
	for _, k := range s.ApproverRequired {
		v, ok := values[k]
		if !ok || v == nil || v == "" {
			e := contract.Errorf(contract.CodeValidationFailed, "请填写%s", k)
			e.Details = map[string]any{"field": k}
			return e
		}
	}
	return nil
}

func stepIndex(steps []ApprovalStepDef, name string) int {
	for i, s := range steps {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// reject 按 onReject 处理拒绝（第 11.5.2 节第 5 条，ADR-074）：back_to_previous 回到上一个步骤；onReject.to 为步骤名且该步骤
// 已完成时退回到该步骤；back_to_initiator / terminate 结束实例（rejected）。
func (e *Engine) reject(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, idx int) error {
	steps := effectiveSteps(def, row)
	switch def.RejectTo {
	case "", "initiator", "previous", "any_previous":
	default:
		targets, err := e.returnTargets(ctx, tx, n, row, steps, idx)
		if err != nil {
			return err
		}
		if slices.Contains(targets, def.RejectTo) {
			return e.returnTo(ctx, tx, n, defs, def, row, steps, idx, stepIndex(steps, def.RejectTo))
		}
		return e.rejectToInitiator(ctx, tx, n, defs, def, row, steps, idx)
	}
	if def.OnReject == "back_to_previous" && idx > 0 {
		if _, err := tx.Exec(ctx, sqlq("task_cancel_all", n), row.ID); err != nil {
			return err
		}
		if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
			return err
		}
		return e.enterStep(ctx, tx, n, defs, def, row, idx-1, -1)
	}
	if def.OnReject == "back_to_initiator" {
		return e.rejectToInitiator(ctx, tx, n, defs, def, row, steps, idx)
	}
	return e.finishApproval(ctx, tx, n, defs, def, row, ApprovalRejected)
}

// Withdraw 是 <app>.approval.withdraw：发起人在任何审批人决定之前撤回（第 11.5.2 节第 6 条）。
func (e *Engine) Withdraw(ctx context.Context, p *contract.Principal, app string, instanceID uuid.UUID) error {
	err := appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		row, err := lockApproval(ctx, tx, n, instanceID)
		if err != nil {
			return err
		}
		if row.InitiatorID != p.UserID {
			return contract.Errorf(contract.CodeForbidden, "只有发起人可以撤回")
		}
		if row.Status != ApprovalRunning && row.Status != ApprovalSuspended {
			return contract.Errorf(contract.CodeConflict, "审批实例已不在进行中（%s）", row.Status)
		}
		def, err := e.approvalDefsFor(ctx, app, row)
		if err != nil {
			return err
		}
		if !def.AllowWithdraw {
			return contract.Errorf(contract.CodeForbidden, "该审批不允许撤回")
		}
		var decided int
		if err := tx.QueryRow(ctx, sqlq("task_decided_count", n),
			row.ID).Scan(&decided); err != nil {
			return err
		}
		if decided > 0 {
			return contract.Errorf(contract.CodeConflict, "已有审批人作出决定，不能撤回")
		}
		return e.finishApproval(ctx, tx, n, nil, def, row, ApprovalWithdrawn)
	})
	if err == nil {
		e.notifyApprovalFinished(ctx, app, instanceID, ApprovalWithdrawn)
	}
	return err
}

// Transfer 是 <app>.approval.transfer：审批人把待办任务转给另一个用户（不能转给发起人）。
func (e *Engine) Transfer(ctx context.Context, p *contract.Principal, app string, taskID, to uuid.UUID, comment string) error {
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
			return contract.Errorf(contract.CodeForbidden, "只有任务的审批人本人可以转交")
		}
		if row.Status != ApprovalRunning {
			return contract.Errorf(contract.CodeConflict, "审批实例已不在进行中（%s）", row.Status)
		}
		if to == row.InitiatorID || to == p.UserID {
			return contract.Errorf(contract.CodeInvalidInput, "不能转交给发起人或自己")
		}
		tag, err := tx.Exec(ctx, sqlq("task_decide", n), taskID, TaskTransferred, nullStr(comment), e.d.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return contract.Errorf(contract.CodeConflict, "该任务已处理")
		}
		if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
			return err
		}
		def, err := e.approvalDefsFor(ctx, app, row)
		if err != nil {
			return err
		}
		return e.createTasks(ctx, tx, n, def, row, t.Step, t.Branch, []uuid.UUID{to})
	})
}

// Reassign 是 <app>.approval.reassign：应用负责人或业务管理员为挂起的实例指定审批人（不能指定发起人，第 11.5.2 节第 9 条）。
func (e *Engine) Reassign(ctx context.Context, p *contract.Principal, app string, instanceID uuid.UUID, assignees []uuid.UUID) error {
	if err := e.requireAppAdmin(ctx, p, app); err != nil {
		return err
	}
	return appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		row, err := lockApproval(ctx, tx, n, instanceID)
		if err != nil {
			return err
		}
		if row.Status != ApprovalSuspended {
			return contract.Errorf(contract.CodeConflict, "只能为挂起的实例指定审批人")
		}
		var ids []uuid.UUID
		seen := map[uuid.UUID]bool{}
		for _, a := range assignees {
			if a == row.InitiatorID {
				return contract.Errorf(contract.CodeInvalidInput, "不能指定发起人为审批人")
			}
			if !seen[a] {
				seen[a] = true
				ids = append(ids, a)
			}
		}
		if len(ids) == 0 {
			return contract.Errorf(contract.CodeInvalidInput, "至少指定一个审批人")
		}
		def, err := e.approvalDefsFor(ctx, app, row)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, sqlq("approval_resume", n), row.ID); err != nil {
			return err
		}
		step := ""
		if row.CurrentStep != nil {
			step = *row.CurrentStep
		}
		return e.createTasks(ctx, tx, n, def, row, step, "", ids)
	})
}

func (e *Engine) requireAppAdmin(ctx context.Context, p *contract.Principal, app string) error {
	if p.IsSystem() {
		return nil
	}
	if e.d.Directory == nil {
		return contract.Errorf(contract.CodeForbidden, "需要应用负责人或业务管理员")
	}
	ok, err := e.d.Directory.IsAppAdmin(ctx, app, p.UserID)
	if err != nil {
		return err
	}
	if !ok {
		return contract.Errorf(contract.CodeForbidden, "需要应用负责人或业务管理员")
	}
	return nil
}
