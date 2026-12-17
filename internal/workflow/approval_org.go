package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 组织审批人、步骤内并行、抄送、退回任意步骤与委托（ADR-072～075）。

// 任务种类与 M3 新增的任务状态。
const (
	TaskKindApprove = "approve"
	TaskKindCC      = "cc"
	TaskCC          = "cc"       // 抄送任务的状态（无需处理）
	TaskReturned    = "returned" // 审批人退回到之前的步骤
)

// 链式审批人默认与最大级数。
const (
	defaultChainLevels = 10
	maxChainLevels     = 20
)

// cutChain 截取链式审批人：按顺序去重，到第一个职级达到 until（含）的人为止，最多 max 级；until 为 nil 时取到 max 级。
func cutChain(levels []OrgUser, until *int, max int) []OrgUser {
	if max <= 0 {
		max = defaultChainLevels
	}
	if max > maxChainLevels {
		max = maxChainLevels
	}
	var out []OrgUser
	seen := map[uuid.UUID]bool{}
	for _, u := range levels {
		if len(out) >= max {
			break
		}
		if u.ID == uuid.Nil || seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		out = append(out, u)
		if until != nil && u.Level >= *until {
			break
		}
	}
	return out
}

// outcome 是步骤（含并行分支）按当前任务判定的结果。
type outcome struct {
	done, rejected bool
	branchDone     []string // 已完成的分支（取消其余待办）
}

// stepOutcome 按任务判定步骤是否完成（第 11.5.2 节第 3 条，ADR-073）：任务按分支分组（非并行步骤只有一组 ""），
// 组内按 mode（single 多于一人时按 any；any 任一同意；all 全部同意），任一组有拒绝即步骤拒绝；
// join = all 时全部组完成、any 时任一组完成即步骤完成。抄送、已转交、已取消、已作废的任务不参与。
func stepOutcome(s ApprovalStepDef, tasks []taskRow) outcome {
	type group struct{ total, pending, approved, rejected int }
	groups := map[string]*group{}
	var order []string
	for _, t := range tasks {
		if (t.Kind != "" && t.Kind != TaskKindApprove) || t.SupersededAt != nil {
			continue
		}
		switch t.Status {
		case TaskTransferred, TaskCancelled, TaskCC:
			continue
		}
		g := groups[t.Branch]
		if g == nil {
			g = &group{}
			groups[t.Branch] = g
			order = append(order, t.Branch)
		}
		g.total++
		switch t.Status {
		case TaskPending:
			g.pending++
		case TaskApproved:
			g.approved++
		case TaskRejected, TaskReturned:
			g.rejected++
		}
	}
	var o outcome
	if len(groups) == 0 {
		return o
	}
	doneCount := 0
	for _, name := range order {
		g := groups[name]
		if g.rejected > 0 {
			o.rejected = true
			return o
		}
		mode := s.Mode
		if b := s.branch(name); b != nil {
			mode = b.Mode
		}
		if mode == "" || (mode == "single" && g.total > 1) {
			mode = "any"
		}
		var done bool
		if mode == "all" {
			done = g.pending == 0 && g.approved > 0
		} else {
			done = g.approved > 0
		}
		if done {
			doneCount++
			o.branchDone = append(o.branchDone, name)
		}
	}
	if s.Join == "any" {
		o.done = doneCount > 0
	} else {
		o.done = doneCount == len(groups)
	}
	return o
}

// ---- 组织审批人解析 ----

// evalString 求值结果为 string 的 CEL；出错时返回 ""、false（该项解析为空，第 5.8 节）。
func evalString(ctx context.Context, env *expr.Env, src string, act expr.Activation) (string, bool) {
	p, err := env.Compile(src, expr.StringResult)
	if err != nil {
		return "", false
	}
	s, err := p.EvalString(ctx, act)
	if err != nil || s == "" {
		return "", false
	}
	return s, true
}

// evalLevel 求值 untilLevel（整数或 CEL，结果 int）；为空或出错时返回 nil（不按职级截止）。
func evalLevel(ctx context.Context, env *expr.Env, src string, act expr.Activation) *int {
	if src == "" {
		return nil
	}
	if n, err := strconv.Atoi(src); err == nil {
		return &n
	}
	want, _ := expr.CELResult("int")
	p, err := env.Compile(src, want)
	if err != nil {
		return nil
	}
	v, err := p.Eval(ctx, act)
	if err != nil {
		return nil
	}
	switch x := v.(type) {
	case int64:
		n := int(x)
		return &n
	case uint64:
		n := int(x)
		return &n
	}
	return nil
}

// initiatorDept 返回发起人的主部门（链式与部门审批人未写 department 时的默认值）。
func initiatorDept(act expr.Activation) string {
	if act.User != nil {
		return act.User.PrimaryDepartment
	}
	return ""
}

// resolveChain 解析链式审批人，返回逐级的审批人（每级一人）。
func (e *Engine) resolveChain(ctx context.Context, env *expr.Env, a AssigneeSpec, act expr.Activation, initiator uuid.UUID) ([]OrgUser, error) {
	if e.d.Directory == nil {
		return nil, nil
	}
	switch {
	case a.ManagerChain != nil:
		c := a.ManagerChain
		of := initiator
		if c.Of != "" {
			s, ok := evalString(ctx, env, c.Of, act)
			if !ok {
				return nil, nil
			}
			id, err := uuid.Parse(s)
			if err != nil {
				return nil, nil
			}
			of = id
		}
		from := max(c.From, 1)
		max := c.MaxLevels
		if max <= 0 {
			max = defaultChainLevels
		}
		all, err := e.d.Directory.ManagerChain(ctx, of, min(from-1+max, maxChainLevels+from))
		if err != nil {
			return nil, err
		}
		if from-1 >= len(all) {
			return nil, nil
		}
		return cutChain(all[from-1:], evalLevel(ctx, env, string(c.UntilLevel), act), max), nil
	case a.LeaderChain != nil:
		c := a.LeaderChain
		dept := initiatorDept(act)
		if c.Department != "" {
			s, ok := evalString(ctx, env, c.Department, act)
			if !ok {
				return nil, nil
			}
			dept = s
		}
		if dept == "" {
			return nil, nil
		}
		max := c.MaxLevels
		if max <= 0 {
			max = defaultChainLevels
		}
		all, err := e.d.Directory.DepartmentLeaders(ctx, dept, min(max, maxChainLevels))
		if err != nil {
			return nil, err
		}
		out := cutChain(all, evalLevel(ctx, env, string(c.UntilLevel), act), max)
		if c.IncludeSupervisor {
			if sup, ok, err := e.d.Directory.DepartmentSupervisor(ctx, dept); err != nil {
				return nil, err
			} else if ok && !slices.ContainsFunc(out, func(u OrgUser) bool { return u.ID == sup }) {
				out = append(out, OrgUser{ID: sup})
			}
		}
		return out, nil
	}
	return nil, nil
}

// resolveOrgAssignee 解析非链式的组织审批人（departmentLeader、position、roleInDepartment）。
func (e *Engine) resolveOrgAssignee(ctx context.Context, app string, env *expr.Env, a AssigneeSpec, act expr.Activation) ([]uuid.UUID, error) {
	if e.d.Directory == nil {
		return nil, nil
	}
	dept := func(src string) (string, bool) {
		if src == "" {
			d := initiatorDept(act)
			return d, d != ""
		}
		return evalString(ctx, env, src, act)
	}
	switch {
	case a.DepartmentLeader != nil:
		d, ok := dept(a.DepartmentLeader.Department)
		if !ok {
			return nil, nil
		}
		ls, err := e.d.Directory.DepartmentLeaders(ctx, d, 1)
		if err != nil || len(ls) == 0 {
			return nil, err
		}
		return []uuid.UUID{ls[0].ID}, nil
	case a.Position != nil:
		d := ""
		if a.Position.Department != "" {
			s, ok := evalString(ctx, env, a.Position.Department, act)
			if !ok {
				return nil, nil
			}
			d = s
		}
		return e.d.Directory.PositionHolders(ctx, a.Position.Code, d, a.Position.IncludeChildren)
	case a.RoleInDepartment != nil:
		d, ok := dept(a.RoleInDepartment.Department)
		if !ok {
			return nil, nil
		}
		return e.d.Directory.RoleInDepartment(ctx, app, a.RoleInDepartment.Role, d)
	}
	return nil, nil
}

// expandChain 把含链式审批人的步骤 s 展开为串行子步骤 <s>#1..n（ADR-072）：每级一人、mode single，
// 继承可填字段；发起人所在的级按 selfApprove 处理（keep 以外去掉）。返回空表示没有可用的审批人。
func (e *Engine) expandChain(ctx context.Context, env *expr.Env, def *ApprovalDef, s ApprovalStepDef, act expr.Activation, initiator uuid.UUID) ([]ApprovalStepDef, error) {
	var users []OrgUser
	for _, a := range s.Assignees {
		us, err := e.resolveChain(ctx, env, a, act, initiator)
		if err != nil {
			return nil, err
		}
		users = append(users, us...)
	}
	users = cutChain(users, nil, maxChainLevels)
	var out []ApprovalStepDef
	for _, u := range users {
		if u.ID == initiator && def.SelfApprove != "keep" {
			continue
		}
		k := len(out) + 1
		out = append(out, ApprovalStepDef{Name: fmt.Sprintf("%s#%d", s.Name, k), Title: fmt.Sprintf("%s（第 %d 级）", s.Title, k),
			Assignees: []AssigneeSpec{{User: u.ID.String()}}, Mode: "single", EditableFields: s.EditableFields,
			ApproverRequired: s.ApproverRequired, ChainOf: s.Name})
	}
	return out, nil
}

// baseStep 返回步骤所属的定义步骤名（链式子步骤为原步骤，加签步骤为其本身）。
func baseStep(s ApprovalStepDef) string {
	if s.ChainOf != "" {
		return s.ChainOf
	}
	return s.Name
}

// ---- 去重与发起人 ----

// filterApprovers 按 selfApprove 与 dedupe 过滤解析结果（ADR-072）。返回过滤后的审批人与是否应跳过本步：
// 解析结果非空、但全部因发起人（selfApprove: skip）或已审批过（dedupe）被去掉时跳过本步。
func (e *Engine) filterApprovers(ctx context.Context, tx pgx.Tx, n store.AppNames, def *ApprovalDef, row *approvalRow, steps []ApprovalStepDef, idx int, ids []uuid.UUID) ([]uuid.UUID, bool, error) {
	if len(ids) == 0 {
		return ids, false, nil
	}
	drop := map[uuid.UUID]bool{}
	if def.Dedupe == "adjacent" || def.Dedupe == "all" {
		if row.reentry == "" || row.reentry != steps[idx].Name {
			prev, err := e.priorApprovers(ctx, tx, n, row, steps, idx, def.Dedupe == "all")
			if err != nil {
				return nil, false, err
			}
			for id := range prev {
				drop[id] = true
			}
		}
	}
	var out []uuid.UUID
	selfOnly := false
	for _, id := range ids {
		if id == row.InitiatorID && def.SelfApprove == "skip" {
			selfOnly = true
			continue
		}
		if !drop[id] {
			out = append(out, id)
		}
	}
	if len(out) == 0 && (selfOnly || len(drop) > 0) {
		return nil, true, nil
	}
	return out, false, nil
}

// priorApprovers 返回之前步骤中已同意的人（含委托的原审批人）：adjacent 只看紧邻的上一个有同意记录的步骤，all 看全部之前的步骤。
func (e *Engine) priorApprovers(ctx context.Context, tx pgx.Tx, n store.AppNames, row *approvalRow, steps []ApprovalStepDef, idx int, all bool) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, sqlq("task_approvers", n), row.ID)
	if err != nil {
		return nil, err
	}
	byStep := map[string][]uuid.UUID{}
	for rows.Next() {
		var step string
		var a uuid.UUID
		var from *uuid.UUID
		if err := rows.Scan(&step, &a, &from); err != nil {
			rows.Close()
			return nil, err
		}
		byStep[step] = append(byStep[step], a)
		if from != nil {
			byStep[step] = append(byStep[step], *from)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[uuid.UUID]bool{}
	for i := idx - 1; i >= 0; i-- {
		us := byStep[steps[i].Name]
		if len(us) == 0 {
			continue
		}
		for _, u := range us {
			out[u] = true
		}
		if !all {
			break
		}
	}
	return out, nil
}

// ---- 抄送 ----

// createCC 为步骤的抄送人生成 kind = cc 的任务（不参与审批、不设超时）并通知。
func (e *Engine) createCC(ctx context.Context, tx pgx.Tx, n store.AppNames, def *ApprovalDef, row *approvalRow, s ApprovalStepDef, env *expr.Env, act expr.Activation) error {
	if len(s.CC) == 0 {
		return nil
	}
	ids, err := e.resolveAssignees(ctx, n.Ref, env, ApprovalStepDef{Name: s.Name, Assignees: s.CC}, act, uuid.Nil)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	now := e.d.Now()
	var taskIDs []string
	for _, id := range ids {
		tid := uuid.Must(uuid.NewV7())
		taskIDs = append(taskIDs, tid.String())
		if _, err := tx.Exec(ctx, sqlq("task_insert_cc", n), tid, row.ID, s.Name, id, now); err != nil {
			return fmt.Errorf("创建抄送: %w", err)
		}
	}
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return err
	}
	return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: ids, Kind: NotifyApproval, Title: "抄送：" + def.Title,
		Link: approvalLink(n.Ref, row.ID)}, "approval:cc:"+strings.Join(taskIDs, ","))
}

// ccOnFinish 在实例结束时为经过的步骤生成 ccOn: approved（只在通过时）/ finished（任何结果）的抄送。
func (e *Engine) ccOnFinish(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, approved bool) error {
	var any bool
	for _, s := range def.Steps {
		if len(s.CC) > 0 && (s.CCOn == "finished" || (s.CCOn == "approved" && approved)) {
			any = true
		}
	}
	if !any {
		return nil
	}
	rows, err := tx.Query(ctx, sqlq("task_steps_entered", n), row.ID)
	if err != nil {
		return err
	}
	entered, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	env, err := e.approvalEnv(defs, row)
	if err != nil {
		return err
	}
	act := e.approvalActivation(ctx, n.Ref, defs, row)
	for _, s := range def.Steps {
		if len(s.CC) == 0 || !(s.CCOn == "finished" || (s.CCOn == "approved" && approved)) {
			continue
		}
		if !slices.ContainsFunc(entered, func(x string) bool { return x == s.Name || strings.HasPrefix(x, s.Name+"#") }) {
			continue
		}
		if err := e.createCC(ctx, tx, n, def, row, s, env, act); err != nil {
			return err
		}
	}
	return nil
}

// ---- 委托 ----

// delegateOf 返回审批人在委托期内的受托人（ADR-075）；受托人是发起人或本人时不委托。
func (e *Engine) delegateOf(ctx context.Context, n store.AppNames, def *ApprovalDef, row *approvalRow, id uuid.UUID) (uuid.UUID, bool, error) {
	if !def.AllowDelegate || e.d.Directory == nil || id == contract.SystemUserID {
		return uuid.Nil, false, nil
	}
	d, ok, err := e.d.Directory.ActiveDelegate(ctx, id, n.Key, e.d.Now())
	if err != nil || !ok || d == id || d == row.InitiatorID || d == uuid.Nil {
		return uuid.Nil, false, err
	}
	return d, true, nil
}

// ---- 退回 ----

// ReturnTo 是 <app>.approval.return_to（ADR-074）：当前步骤的审批人把实例退回到之前已完成的步骤（step）或发起人（step 为 "initiator"）。
// 当前任务记为 returned，其余待办取消；目标步骤到当前步骤之间的任务作废（superseded_at），重新进入目标步骤并重新解析审批人。
// 退回发起人等同拒绝（back_to_initiator）：实例 rejected、释放审批锁，发起人修改后重新提交。
func (e *Engine) ReturnTo(ctx context.Context, p *contract.Principal, app string, taskID uuid.UUID, step, comment string) error {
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
			return contract.Errorf(contract.CodeForbidden, "只有任务的审批人本人可以退回")
		}
		if row.Status != ApprovalRunning {
			return contract.Errorf(contract.CodeConflict, "审批实例已不在进行中（%s）", row.Status)
		}
		if t.Status != TaskPending || t.Kind == TaskKindCC || row.CurrentStep == nil || *row.CurrentStep != t.Step {
			return contract.Errorf(contract.CodeConflict, "该任务已处理")
		}
		defs, err := e.d.Defs.Version(ctx, app, row.DSLVersion)
		if err != nil {
			return err
		}
		def := e.approvalDef(defs, row)
		if def == nil {
			return fmt.Errorf("审批定义 %s 不存在", row.ApprovalID)
		}
		if !def.AllowReturn {
			return contract.Errorf(contract.CodeForbidden, "该审批不允许退回到指定步骤")
		}
		steps := effectiveSteps(def, row)
		idx := stepIndex(steps, t.Step)
		target := -1
		if step != "initiator" && step != "" {
			targets, err := e.returnTargets(ctx, tx, n, row, steps, idx)
			if err != nil {
				return err
			}
			if !slices.Contains(targets, step) {
				return contract.Errorf(contract.CodeInvalidInput, "只能退回到已完成的步骤或发起人")
			}
			target = stepIndex(steps, step)
		}
		if _, err := tx.Exec(ctx, sqlq("task_decide", n), taskID, TaskReturned, nullStr(comment), e.d.Now()); err != nil {
			return err
		}
		if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
			return err
		}
		e.audit(ctx, tx, n, row, "approval.return", map[string]any{"from": t.Step, "to": cmpOr(step, "initiator"), "by": p.UserID.String(), "comment": comment})
		row.Purpose.Returns = append(row.Purpose.Returns, returnRecord{At: e.d.Now(), By: p.UserID.String(), FromStep: t.Step, ToStep: cmpOr(step, "initiator"), Comment: comment})
		b, _ := json.Marshal(row.Purpose)
		if _, err := tx.Exec(ctx, sqlq("approval_set_purpose", n), row.ID, b); err != nil {
			return err
		}
		return e.returnTo(ctx, tx, n, defs, def, row, steps, idx, target)
	})
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// returnTo 执行退回：target < 0 为退回发起人。
func (e *Engine) returnTo(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, steps []ApprovalStepDef, idx, target int) error {
	if _, err := tx.Exec(ctx, sqlq("task_cancel_all", n), row.ID); err != nil {
		return err
	}
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return err
	}
	if target < 0 {
		return e.rejectToInitiator(ctx, tx, n, defs, def, row, steps, idx)
	}
	var names []string
	for i := target; i <= idx && i < len(steps); i++ {
		names = append(names, steps[i].Name)
	}
	if _, err := tx.Exec(ctx, sqlq("task_supersede_steps", n), row.ID, names, e.d.Now()); err != nil {
		return err
	}
	row.reentry = steps[target].Name
	return e.enterStep(ctx, tx, n, defs, def, row, target, 1)
}

// rejectToInitiator 结束实例（rejected）并记下退回时所在的定义步骤（resubmit: to_returner 时重新提交从这里开始）。
func (e *Engine) rejectToInitiator(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, steps []ApprovalStepDef, idx int) error {
	if idx >= 0 && idx < len(steps) && def.Resubmit == "to_returner" {
		row.Purpose.ReturnedAt = baseStep(steps[idx])
		b, _ := json.Marshal(row.Purpose)
		if _, err := tx.Exec(ctx, sqlq("approval_set_purpose", n), row.ID, b); err != nil {
			return err
		}
	}
	return e.finishApproval(ctx, tx, n, defs, def, row, ApprovalRejected)
}

// returnTargets 返回当前步骤之前、有未作废的同意任务的步骤名（按执行顺序）。
func (e *Engine) returnTargets(ctx context.Context, tx pgx.Tx, n store.AppNames, row *approvalRow, steps []ApprovalStepDef, idx int) ([]string, error) {
	rows, err := tx.Query(ctx, sqlq("task_approvers", n), row.ID)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for rows.Next() {
		var step string
		var a uuid.UUID
		var from *uuid.UUID
		if err := rows.Scan(&step, &a, &from); err != nil {
			rows.Close()
			return nil, err
		}
		done[step] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []string
	for i := 0; i < idx && i < len(steps); i++ {
		if done[steps[i].Name] {
			out = append(out, steps[i].Name)
		}
	}
	return out, nil
}

// resubmitStart 返回重新提交时的起始步骤下标（resubmit: to_returner，ADR-074）：同一记录上一个实例被退回发起人时
// 从退回人所在的定义步骤开始；否则为 0。
func (e *Engine) resubmitStart(ctx context.Context, tx pgx.Tx, n store.AppNames, def *ApprovalDef, row *approvalRow) (int, error) {
	if def.Resubmit != "to_returner" || row.RecordID == nil || row.ObjectID == nil {
		return 0, nil
	}
	var raw []byte
	err := tx.QueryRow(ctx, sqlq("approval_last_for_record", n), *row.ObjectID, *row.RecordID, row.ApprovalID, row.ID).Scan(&raw)
	if err == pgx.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var p approvalPurpose
	_ = json.Unmarshal(raw, &p)
	if p.ReturnedAt == "" {
		return 0, nil
	}
	if i := stepIndex(effectiveSteps(def, row), p.ReturnedAt); i > 0 {
		return i, nil
	}
	return 0, nil
}
