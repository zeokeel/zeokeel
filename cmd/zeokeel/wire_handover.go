package main

// 本文件装配离职交接与审批委托转交（ADR-075、076）：platform.RecordHandover 由 data（负责人、分享）、
// workflow（待办转交、审批定义）与应用 role_binding 实现（platform → data / workflow 注入边，第 3.3 节）。

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type recordHandover struct{ w *wiring }

var _ platform.RecordHandover = recordHandover{}

// registerHandoverJobs 在 worker 中登记离职交接任务（platform.handover）。
func (w *wiring) registerHandoverJobs() {
	w.worker.Handle(platform.JobKindHandover, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		res, err := w.platform.HandleHandoverJob(ctx, j.Payload)
		return queue.Outcome{Result: res}, err
	}})
}

// appSysTx 以应用 rw 角色、system 会话执行（读写应用系统表）。
func (h recordHandover) appSysTx(ctx context.Context, app string, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	sess := store.Session{UserID: contract.SystemUserID.String(), RoleIDs: []string{store.RoleAdminID}, DeptIDs: []string{}, RequestID: "handover:" + uuid.NewString()}
	return store.InTx(ctx, h.w.pools.Runtime, store.TxOptions{Role: n.RWRole, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, tx, n)
	})
}

func (h recordHandover) pendingTasks(ctx context.Context, app string, from uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := h.appSysTx(ctx, app, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		rows, err := tx.Query(ctx, `SELECT id FROM `+pgx.Identifier{n.SysSchema, "approval_task"}.Sanitize()+
			` WHERE assignee_id = $1 AND status = 'pending' AND kind = 'approve' ORDER BY created_at, id`, from)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return ids, err
}

// Counts 实现 platform.RecordHandover。
func (h recordHandover) Counts(ctx context.Context, app string, from uuid.UUID) (platform.HandoverCounts, error) {
	m, err := h.w.dataModel(ctx, app)
	if err != nil {
		return platform.HandoverCounts{}, err
	}
	recs, shares, err := h.w.data.HandoverCounts(ctx, m, from)
	if err != nil {
		return platform.HandoverCounts{}, err
	}
	tasks, err := h.pendingTasks(ctx, app, from)
	if err != nil {
		return platform.HandoverCounts{}, fmt.Errorf("统计待办审批: %w", err)
	}
	return platform.HandoverCounts{Records: recs, Tasks: len(tasks), Shares: shares}, nil
}

// TransferOwnership 实现 platform.RecordHandover。
func (h recordHandover) TransferOwnership(ctx context.Context, app string, from, to uuid.UUID, batch int) (int, bool, error) {
	m, err := h.w.dataModel(ctx, app)
	if err != nil {
		return 0, false, err
	}
	return h.w.data.TransferOwnership(ctx, m, from, to, batch)
}

// TransferShares 实现 platform.RecordHandover。
func (h recordHandover) TransferShares(ctx context.Context, app string, from, to uuid.UUID) (int, error) {
	m, err := h.w.dataModel(ctx, app)
	if err != nil {
		return 0, err
	}
	return h.w.data.TransferShares(ctx, m, from, to)
}

// TransferTasks 实现 platform.RecordHandover：以原审批人身份逐个转交（workflow.Engine.Transfer，审批历史记录转交意见）。
func (h recordHandover) TransferTasks(ctx context.Context, app string, from, to uuid.UUID, reason string) (int, []string, error) {
	ids, err := h.pendingTasks(ctx, app, from)
	if err != nil {
		return 0, nil, err
	}
	p := &contract.Principal{UserID: from, ClientID: "system", Channel: contract.ChannelWorkflow}
	return transferEach(ids, func(id uuid.UUID) error { return h.w.wf.Transfer(ctx, p, app, id, to, reason) })
}

// transferEach 逐个转交；业务原因不能转交的（如接收人是发起人、任务已处理）记入 skipped，其他错误中止。
func transferEach(ids []uuid.UUID, transfer func(uuid.UUID) error) (int, []string, error) {
	moved, skipped := 0, []string{}
	for _, id := range ids {
		err := transfer(id)
		var ce *contract.Error
		switch {
		case err == nil:
			moved++
		case errors.As(err, &ce) && slices.Contains([]contract.Code{contract.CodeInvalidInput, contract.CodeConflict, contract.CodeForbidden,
			contract.CodeNotFound, contract.CodeValidationFailed}, ce.Code):
			skipped = append(skipped, fmt.Sprintf("待办 %s：%s", id, ce.Message))
		default:
			return moved, skipped, fmt.Errorf("转交待办 %s: %w", id, err)
		}
	}
	return moved, skipped, nil
}

// TransferRoleBindings 实现 platform.RecordHandover：把 from 的直接角色绑定（含按部门授予）复制给 to，已有的跳过。
func (h recordHandover) TransferRoleBindings(ctx context.Context, app string, from, to uuid.UUID) (int, error) {
	var n int64
	err := h.appSysTx(ctx, app, func(ctx context.Context, tx pgx.Tx, an store.AppNames) error {
		tbl := pgx.Identifier{an.SysSchema, "role_binding"}.Sanitize()
		tag, err := tx.Exec(ctx, `INSERT INTO `+tbl+` (role_id, subject_type, subject_id, include_sub_departments, scope_dept_id, scope_include_children, created_by, created_at)
SELECT role_id, 'user', $2, include_sub_departments, scope_dept_id, scope_include_children, $3, now() FROM `+tbl+`
 WHERE subject_type = 'user' AND subject_id = $1 ON CONFLICT DO NOTHING`, from, to, contract.SystemUserID)
		if err != nil {
			return err
		}
		if n = tag.RowsAffected(); n > 0 {
			return authz.NotifyRolesChanged(ctx, tx, app)
		}
		return nil
	})
	if err == nil && n > 0 && h.w.subjects != nil {
		h.w.subjects.Invalidate(app)
	}
	return int(n), err
}

// StaticAssigneeRefs 实现 platform.RecordHandover：当前发布版本中写死此人的审批人 / 抄送人，以及此人的直接角色绑定。
func (h recordHandover) StaticAssigneeRefs(ctx context.Context, app string, user uuid.UUID) ([]string, error) {
	var refs []string
	defs, err := h.w.wfDefs.Current(ctx, app)
	switch {
	case errors.Is(err, workflow.ErrNotPublished):
	case err != nil:
		return nil, err
	default:
		refs = approvalRefs(defs, user)
	}
	var roles []string
	err = h.appSysTx(ctx, app, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT role_id FROM `+pgx.Identifier{n.SysSchema, "role_binding"}.Sanitize()+
			` WHERE subject_type = 'user' AND subject_id = $1 ORDER BY role_id`, user)
		if err != nil {
			return err
		}
		roles, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, err
	}
	pol, _ := h.w.policy(app)
	for _, id := range roles {
		name := id
		if pol != nil {
			if r, ok := pol.Role(id); ok && r.Title != "" {
				name = r.Title
			}
		}
		refs = append(refs, fmt.Sprintf("此人直接拥有角色「%s」", name))
	}
	return refs, nil
}

// approvalRefs 列出审批定义中按用户 ID 写死此人的审批人与抄送人（含表达式中出现此人 ID 的）。
func approvalRefs(defs *workflow.AppDefs, user uuid.UUID) []string {
	uid := user.String()
	hit := func(as []workflow.AssigneeSpec) bool {
		return slices.ContainsFunc(as, func(a workflow.AssigneeSpec) bool {
			return strings.EqualFold(a.User, uid) || strings.Contains(strings.ToLower(a.Expr), uid)
		})
	}
	title := func(t, n string) string {
		if t != "" {
			return t
		}
		return n
	}
	var out []string
	names := make([]string, 0, len(defs.Approvals))
	for k := range defs.Approvals {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		a := defs.Approvals[k]
		for _, s := range a.Steps {
			step := title(s.Title, s.Name)
			if hit(s.Assignees) {
				out = append(out, fmt.Sprintf("审批「%s」的步骤「%s」指定此人为审批人", title(a.Title, a.Name), step))
			}
			for _, b := range s.Parallel {
				if hit(b.Assignees) {
					out = append(out, fmt.Sprintf("审批「%s」的步骤「%s」分支「%s」指定此人为审批人", title(a.Title, a.Name), step, title(b.Title, b.Name)))
				}
			}
			if hit(s.CC) {
				out = append(out, fmt.Sprintf("审批「%s」的步骤「%s」抄送此人", title(a.Title, a.Name), step))
			}
		}
	}
	return out
}
