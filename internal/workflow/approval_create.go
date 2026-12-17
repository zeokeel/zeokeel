package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 创建 ----

// StartTransitionApproval 在写入管道事务 tx（zeokeel_app_<key>_rw）中创建流转型审批实例并加审批锁（第 11.5.2 节第 1 条）：
// 解析第一个满足 when 的步骤、创建任务与通知、发出 <反转组名>.approval.requested。返回实例 ID。
// 记录已有进行中的审批时返回 record_locked。
func (e *Engine) StartTransitionApproval(ctx context.Context, tx pgx.Tx, r TransitionApprovalRequest) (uuid.UUID, error) {
	defs, err := e.d.Defs.Current(ctx, r.App)
	if err != nil {
		return uuid.Nil, err
	}
	def := defs.Approvals[r.ApprovalName]
	if def == nil {
		return uuid.Nil, contract.Errorf(contract.CodeInternal, "审批 %s 不存在", r.ApprovalName)
	}
	n, err := store.AppNamesFor(r.App)
	if err != nil {
		return uuid.Nil, err
	}
	obj, rec := r.ObjectID, r.RecordID
	row := &approvalRow{ID: uuid.Must(uuid.NewV7()), ApprovalID: def.ID, DSLVersion: defs.Version, ObjectID: &obj, RecordID: &rec,
		Purpose: approvalPurpose{Type: "transition", Name: r.Transition, Input: r.Input, Object: r.ObjectName, Record: r.Record, Title: def.Title,
			RecordFields: toRecordFields(r.RecordFields)},
		InitiatorID: r.Initiator, Status: ApprovalRunning, CreatedAt: e.d.Now()}
	if err := e.createApproval(ctx, tx, n, defs, def, row); err != nil {
		return uuid.Nil, err
	}
	return row.ID, nil
}

// StartCapabilityApproval 为 Confirm = approval 的能力创建审批实例（第 10.6.4 节，registry.ApprovalStarter）。
func (e *Engine) StartCapabilityApproval(ctx context.Context, call *contract.Call) (*contract.Result, error) {
	app, _, _ := strings.Cut(call.CapabilityID, ".")
	defs, err := e.d.Defs.Current(ctx, app)
	if err != nil {
		return nil, err
	}
	name := CapabilityApprovalName(app, call.CapabilityID)
	def := defs.Approvals[name]
	if def == nil {
		def = defaultCapabilityApproval(name)
	}
	p := call.Principal
	fc := &FrozenCall{Capability: call.CapabilityID, Args: call.Args, ArgsHash: call.ArgsHash,
		Principal: FrozenPrincipal{UserID: p.UserID, ClientID: p.ClientID, Scopes: p.Scopes, Channel: p.Channel,
			AllowedCaps: append([]string(nil), p.AllowedCaps...), AgentOrigin: p.AgentOrigin}}
	if fc.ArgsHash == "" {
		sum := sha256.Sum256(call.Args)
		fc.ArgsHash = hex.EncodeToString(sum[:])
	}
	row := &approvalRow{ID: uuid.Must(uuid.NewV7()), ApprovalID: def.ID, DSLVersion: defs.Version,
		Purpose: approvalPurpose{Type: "capability", Title: def.Title}, FrozenCall: fc, InitiatorID: p.UserID, Status: ApprovalRunning,
		CreatedAt: e.d.Now()}
	err = appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		return e.createApproval(ctx, tx, n, defs, def, row)
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: map[string]any{"status": "pending_approval", "approvalInstanceId": row.ID.String()},
		Text: "已提交审批，审批通过后自动执行（审批实例 " + row.ID.String() + "）"}, nil
}

func (e *Engine) createApproval(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow) error {
	purpose, _ := json.Marshal(row.Purpose)
	var frozen any
	if row.FrozenCall != nil {
		frozen = jsonOrNil(row.FrozenCall)
	}
	_, err := tx.Exec(ctx, sqlq("approval_insert", n),
		row.ID, row.ApprovalID, row.DSLVersion, row.ObjectID, row.RecordID, purpose, frozen, row.InitiatorID, row.CreatedAt)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation {
			return contract.Errorf(contract.CodeRecordLocked, "该记录已有进行中的审批")
		}
		return fmt.Errorf("创建审批实例: %w", err)
	}
	start, err := e.resubmitStart(ctx, tx, n, def, row)
	if err != nil {
		return err
	}
	if err := e.enterStep(ctx, tx, n, defs, def, row, start, 1); err != nil {
		return err
	}
	return e.approvalEvent(ctx, tx, n, row, "requested", "")
}

// enterStep 从 from 开始（dir = 1 向后、-1 向前）查找第一个满足 when 的步骤，创建任务；没有步骤时实例 approved（向前时 rejected）。
// 链式步骤在首次进入时展开为子步骤（ADR-072）；并行步骤为每个分支创建任务（ADR-073）；进入时生成 ccOn: enter 的抄送。
func (e *Engine) enterStep(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, from, dir int) error {
	env, err := e.approvalEnv(defs, row)
	if err != nil {
		return err
	}
	act := e.approvalActivation(ctx, n.Ref, defs, row)
	for i := from; i >= 0; i += dir {
		steps := effectiveSteps(def, row)
		if i >= len(steps) {
			break
		}
		s := steps[i]
		if !e.stepApplies(ctx, env, s, act) {
			continue
		}
		if s.hasChain() && s.ChainOf == "" {
			subs, err := e.expandChain(ctx, env, def, s, act, row.InitiatorID)
			if err != nil {
				return err
			}
			if len(subs) > 0 {
				after := s.Name
				for _, sub := range subs {
					row.Purpose.Inserted = append(row.Purpose.Inserted, insertedStep{After: after, Step: sub})
					after = sub.Name
				}
				row.Purpose.Expanded = append(row.Purpose.Expanded, s.Name)
				b, _ := json.Marshal(row.Purpose)
				if _, err := tx.Exec(ctx, sqlq("approval_set_purpose", n), row.ID, b); err != nil {
					return err
				}
				if s.CCOn == "enter" {
					if err := e.createCC(ctx, tx, n, def, row, s, env, act); err != nil {
						return err
					}
				}
				// 原步骤已从 effectiveSteps 中去掉，同一下标即第一个（向前时为最后一个）子步骤
				if dir < 0 {
					i += len(subs) // 循环递减后为最后一个子步骤
				} else {
					i-- // 循环递增后为第一个子步骤
				}
				continue
			}
		}
		type batch struct {
			branch string
			ids    []uuid.UUID
		}
		var batches []batch
		total := 0
		skip := false
		if len(s.Parallel) > 0 {
			for _, b := range s.Parallel {
				if !e.stepApplies(ctx, env, ApprovalStepDef{When: b.When}, act) {
					continue
				}
				ids, err := e.resolveAssignees(ctx, n.Ref, env, ApprovalStepDef{Name: s.Name, Assignees: b.Assignees}, act, e.excludeOf(def, row))
				if err != nil {
					return err
				}
				if len(ids) == 0 {
					e.audit(ctx, tx, n, row, "approval.branch_empty", map[string]any{"step": s.Name, "branch": b.Name})
					continue
				}
				batches = append(batches, batch{b.Name, ids})
				total += len(ids)
			}
		} else {
			ids, err := e.resolveAssignees(ctx, n.Ref, env, s, act, e.excludeOf(def, row))
			if err != nil {
				return err
			}
			ids, skip, err = e.filterApprovers(ctx, tx, n, def, row, steps, i, ids)
			if err != nil {
				return err
			}
			if s.Mode == "single" && len(ids) > 1 {
				e.audit(ctx, tx, n, row, "approval.single_multiple", map[string]any{"step": s.Name, "assignees": len(ids)})
			}
			batches = append(batches, batch{"", ids})
			total = len(ids)
		}
		if skip {
			e.audit(ctx, tx, n, row, "approval.step_skipped", map[string]any{"step": s.Name})
			continue
		}
		row.reentry = ""
		status := ApprovalRunning
		if total == 0 {
			status = ApprovalSuspended
		}
		if _, err := tx.Exec(ctx, sqlq("approval_set_step", n), row.ID, s.Name, status); err != nil {
			return err
		}
		row.CurrentStep, row.Status = &s.Name, status
		if s.ChainOf == "" && s.CCOn == "enter" {
			if err := e.createCC(ctx, tx, n, def, row, s, env, act); err != nil {
				return err
			}
		}
		if status == ApprovalSuspended {
			admins, err := e.appAdmins(ctx, n.Ref)
			if err != nil {
				return err
			}
			return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: admins, Kind: NotifyApproval,
				Title: "审批缺少审批人，需要指定：" + def.Title, Link: approvalLink(n.Ref, row.ID), Email: true},
				fmt.Sprintf("approval:%s:suspended:%s", row.ID, s.Name))
		}
		for _, b := range batches {
			if err := e.createTasks(ctx, tx, n, def, row, s.Name, b.branch, b.ids); err != nil {
				return err
			}
		}
		return nil
	}
	if dir < 0 {
		return e.finishApproval(ctx, tx, n, defs, def, row, ApprovalRejected)
	}
	return e.finishApproval(ctx, tx, n, defs, def, row, ApprovalApproved)
}

// excludeOf 返回解析审批人时要去掉的人：selfApprove 为 exclude（默认）时为发起人；skip / keep 时不在解析阶段去掉。
func (e *Engine) excludeOf(def *ApprovalDef, row *approvalRow) uuid.UUID {
	if def.SelfApprove == "skip" || def.SelfApprove == "keep" {
		return uuid.Nil
	}
	return row.InitiatorID
}

func (e *Engine) appAdmins(ctx context.Context, app string) ([]uuid.UUID, error) {
	if e.d.Directory == nil {
		return nil, nil
	}
	return e.d.Directory.AppAdmins(ctx, app)
}

// approvalLink 是审批通知的链接；app 为应用引用，测试环境另带 "env": "test"（第 4.5.5 节）。
func approvalLink(app string, id uuid.UUID) json.RawMessage {
	m := map[string]string{"app": appKey(app), "object": "approval", "id": id.String()}
	if appEnv(app).IsTest() {
		m["env"] = string(contract.EnvTest)
	}
	b, _ := json.Marshal(m)
	return b
}

func (e *Engine) createTasks(ctx context.Context, tx pgx.Tx, n store.AppNames, def *ApprovalDef, row *approvalRow, step, branch string, ids []uuid.UUID) error {
	now := e.d.Now()
	var due *time.Time
	if def.Timeout != nil {
		d := now.Add(def.Timeout.After)
		due = &d
	}
	subs, err := e.substituteOutsiders(ctx, n, row, ids)
	if err != nil {
		return err
	}
	var taskIDs []string
	notify := make([]uuid.UUID, 0, len(ids))
	for i, id := range ids {
		tid := uuid.Must(uuid.NewV7())
		taskIDs = append(taskIDs, tid.String())
		assignee := id
		var from *uuid.UUID
		if subs[i] != nil {
			assignee = substituteTarget(row)
		} else if d, ok, err := e.delegateOf(ctx, n, def, row, id); err != nil {
			return fmt.Errorf("读取审批委托: %w", err)
		} else if ok {
			orig := id
			assignee, from = d, &orig
		}
		if _, err := tx.Exec(ctx, sqlq("task_insert", n), tid, row.ID, step, assignee, now, due, subs[i], branch, from); err != nil {
			return fmt.Errorf("创建审批任务: %w", err)
		}
		if !slices.Contains(notify, assignee) {
			notify = append(notify, assignee)
		}
	}
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return err
	}
	ids = notify
	if due != nil {
		if err := e.enqueueApprovalTimeout(ctx, tx, n.Ref, row.ID, step, *due); err != nil {
			return err
		}
	}
	return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: ids, Kind: NotifyApproval, Title: "待审批：" + def.Title,
		Link: approvalLink(n.Ref, row.ID), Email: true}, "approval:tasks:"+strings.Join(taskIDs, ","))
}

func (e *Engine) finishApproval(ctx context.Context, tx pgx.Tx, n store.AppNames, defs *AppDefs, def *ApprovalDef, row *approvalRow, status string) error {
	if _, err := tx.Exec(ctx, sqlq("approval_finish", n),
		row.ID, status, e.d.Now()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, sqlq("task_cancel_all", n), row.ID); err != nil {
		return err
	}
	if err := e.syncTodos(ctx, tx, n, row.ID); err != nil {
		return err
	}
	row.Status = status
	if def != nil && defs != nil && status != ApprovalWithdrawn {
		if err := e.ccOnFinish(ctx, tx, n, defs, def, row, status == ApprovalApproved); err != nil {
			return err
		}
	}
	result := map[string]string{ApprovalApproved: "approved", ApprovalRejected: "rejected", ApprovalWithdrawn: "withdrawn"}[status]
	if err := e.approvalEvent(ctx, tx, n, row, "completed", result); err != nil {
		return err
	}
	title := map[string]string{"approved": "审批已通过", "rejected": "审批被拒绝", "withdrawn": "审批已撤回"}[result]
	return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: []uuid.UUID{row.InitiatorID}, Kind: NotifyApproval,
		Title: title + "：" + row.Purpose.Title, Link: approvalLink(n.Ref, row.ID)}, "approval:"+row.ID.String()+":"+result)
}

// approvalEvent 发出 <反转组名>.approval.requested / completed（第 5.7.2 节）。
func (e *Engine) approvalEvent(ctx context.Context, tx pgx.Tx, n store.AppNames, row *approvalRow, kind, result string) error {
	data := map[string]any{"instanceId": row.ID.String()}
	if row.RecordID != nil {
		rec := map[string]any{"id": row.RecordID.String()}
		for k, v := range row.Purpose.Record {
			rec[k] = v
		}
		data["record"] = rec
	}
	data["initiator"] = row.InitiatorID.String()
	if kind != "requested" {
		data["result"] = result
	}
	name := row.ApprovalID
	if defs, err := e.d.Defs.Version(ctx, n.Ref, row.DSLVersion); err == nil {
		if a := e.approvalDef(defs, row); a != nil {
			name = a.Name
		}
	}
	ev, err := NewEvent(e.d.DeploymentID, n.Ref, e.prefix+".approval."+kind, n.Key+"/"+name, data, e.d.Now())
	if err != nil {
		return err
	}
	ev.Depth = contract.ChainDepth(ctx)
	return WriteOutbox(ctx, tx, n.Ref, ev)
}

// audit 写应用审计（失败只记录日志）。
func (e *Engine) audit(ctx context.Context, tx pgx.Tx, n store.AppNames, row *approvalRow, capability string, summary map[string]any) {
	b, _ := json.Marshal(summary)
	_, err := tx.Exec(ctx, pq("audit_savepoint"))
	if err == nil {
		// 接入应用审计哈希链（第 10.8.1 节）。
		var chain store.AuditChain
		if chain, err = store.AppAuditChain(n.Ref); err == nil {
			uid, ch := uuid.MustParse(store.SystemUserID), "workflow"
			_, err = store.AppendAudit(ctx, tx, chain, store.AuditEntry{ID: uuid.Must(uuid.NewV7()), At: e.d.Now(), UserID: &uid,
				Channel: &ch, CapabilityID: capability, Outcome: "ok", ResultSummary: b, ObjectID: row.ObjectID, RecordIDs: recordIDs(row)})
		}
		if err != nil {
			_, _ = tx.Exec(ctx, pq("audit_rollback"))
		} else {
			_, _ = tx.Exec(ctx, pq("audit_release"))
		}
	}
	if err != nil {
		e.d.Logger.Warn("写应用审计失败", "capability", capability, "err", err)
	}
}

func recordIDs(row *approvalRow) []uuid.UUID {
	if row.RecordID == nil {
		return nil
	}
	return []uuid.UUID{*row.RecordID}
}

// RecordLocked 报告记录是否处于审批锁定（写入管道第 6 步，第 11.5.1 节）：
// 存在 running / suspended，或 approved 且未执行的实例，且对应 Approval 的 lockRecord = true。tx 为写入管道事务。
func (e *Engine) RecordLocked(ctx context.Context, tx pgx.Tx, app, objectID string, recordID uuid.UUID) (bool, error) {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(ctx, sqlq("approval_locking", n), objectID, recordID)
	if err != nil {
		return false, err
	}
	type ref struct {
		id string
		v  int64
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.id, &r.v); err != nil {
			rows.Close()
			return false, err
		}
		refs = append(refs, r)
	}
	rows.Close()
	for _, r := range refs {
		defs, err := e.d.Defs.Version(ctx, app, r.v)
		if err != nil {
			return true, nil // 无法确认时按锁定处理
		}
		if a := defs.ApprovalByID(r.id); a == nil || a.LockRecord {
			return true, nil
		}
	}
	return false, rows.Err()
}
