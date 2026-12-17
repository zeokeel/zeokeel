package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// ---- 审批通过后的执行（approval.execute 订阅者） ----

type approvalExecPayload struct {
	App        string    `json:"app"`
	InstanceID uuid.UUID `json:"instance_id"`
}

func isTransient(err error) bool {
	switch contract.AsError(err).Code {
	case contract.CodeUnavailable, contract.CodeRateLimited, contract.CodeInternal:
		return true
	}
	return false
}

// handleApprovalExecute 执行审批通过的 purpose（第 11.5.2 节第 4 条）。
func (e *Engine) handleApprovalExecute(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p approvalExecPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	var row *approvalRow
	err := appTx(ctx, e.d.DB, p.App, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		var err error
		row, err = scanApproval(tx.QueryRow(ctx, sqlq("approval_get", n), p.InstanceID))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return queue.Outcome{}, nil
	}
	if err != nil {
		return queue.Outcome{}, err
	}
	if row.Status != ApprovalApproved || row.ExecutedAt != nil {
		return queue.Outcome{}, nil
	}
	err = e.executeApproved(ctx, p.App, row)
	if err == nil {
		return queue.Outcome{}, nil
	}
	if isTransient(err) && j.Attempts < j.MaxAttempts {
		return queue.Outcome{}, err
	}
	if ferr := e.markApprovedFailed(ctx, p.App, row.ID, err); ferr != nil {
		return queue.Outcome{}, ferr
	}
	// 审批已通过但执行最终失败：回调注入钩子（Agent 任务回灌 execution_failed，避免等 24h TTL）。
	e.notifyApprovalFinished(ctx, p.App, row.ID, "failed")
	return queue.Outcome{}, nil
}

func (e *Engine) executeApproved(ctx context.Context, app string, row *approvalRow) error {
	switch row.Purpose.Type {
	case "transition":
		if e.d.Transitions == nil || row.RecordID == nil || row.ObjectID == nil {
			return contract.Errorf(contract.CodeUnavailable, "流转执行器不可用")
		}
		in, _ := json.Marshal(row.Purpose.Input)
		return e.d.Transitions.RunApprovedTransition(ctx, ApprovedTransition{App: app, ObjectID: *row.ObjectID, RecordID: *row.RecordID,
			Transition: row.Purpose.Name, Input: in, Initiator: row.InitiatorID, ApprovalInstanceID: row.ID,
			Claim: func(ctx context.Context, tx pgx.Tx) (bool, error) { return claimApproval(ctx, tx, app, row.ID) }})
	case "capability":
		if e.d.ApprovedCalls == nil || row.FrozenCall == nil {
			return contract.Errorf(contract.CodeUnavailable, "能力执行器不可用")
		}
		fc := row.FrozenCall
		pr := &contract.Principal{UserID: fc.Principal.UserID, ClientID: fc.Principal.ClientID, Scopes: fc.Principal.Scopes,
			Channel: fc.Principal.Channel, Env: appEnv(app),
			AllowedCaps: append([]string(nil), fc.Principal.AllowedCaps...), AgentOrigin: fc.Principal.AgentOrigin}
		if _, err := e.d.ApprovedCalls.InvokeApproved(ctx, pr, fc.Capability, fc.Args, "approval:"+row.ID.String()); err != nil {
			return err
		}
		// handler 自己开启事务，executed_at 在另一事务中设置；重放由幂等键去重。
		return appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			_, err := tx.Exec(ctx, sqlq("approval_mark_executed", n), row.ID)
			return err
		})
	}
	return contract.Errorf(contract.CodeInvalidInput, "未知的审批目的 %s", row.Purpose.Type)
}

// claimApproval 锁定实例并在 approved 且未执行时设置 executed_at（与流转写入同一事务）。
func claimApproval(ctx context.Context, tx pgx.Tx, app string, id uuid.UUID) (bool, error) {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return false, err
	}
	row, err := lockApproval(ctx, tx, n, id)
	if err != nil {
		return false, err
	}
	if row.Status != ApprovalApproved || row.ExecutedAt != nil {
		return false, nil
	}
	_, err = tx.Exec(ctx, sqlq("approval_mark_executed", n), id)
	return err == nil, err
}

// markApprovedFailed 把实例置为 approved_failed（释放审批锁）并通知发起人（第 11.5.2 节第 4 条）。
func (e *Engine) markApprovedFailed(ctx context.Context, app string, id uuid.UUID, cause error) error {
	ce := contract.AsError(cause)
	return appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		row, err := lockApproval(ctx, tx, n, id)
		if err != nil {
			return err
		}
		if row.Status != ApprovalApproved || row.ExecutedAt != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, sqlq("approval_mark_failed", n), id); err != nil {
			return err
		}
		return EnqueueNotification(ctx, tx, Notification{App: app, Users: []uuid.UUID{row.InitiatorID}, Kind: NotifyApproval,
			Title: "审批已通过但执行失败：" + row.Purpose.Title, Body: ce.Message, Link: approvalLink(app, id), Email: true},
			"approval:"+id.String()+":failed")
	})
}

// approvalExecuteExhausted 处理 approval.execute 最终失败（如租约过期达到上限）。
func (e *Engine) approvalExecuteExhausted(ctx context.Context, j *queue.Job, err error) {
	var p approvalExecPayload
	if json.Unmarshal(j.Payload, &p) != nil {
		return
	}
	if merr := e.markApprovedFailed(ctx, p.App, p.InstanceID, err); merr != nil {
		e.d.Logger.Error("标记审批执行失败", "instance", p.InstanceID, "err", merr)
	}
}

// substituteTarget 返回测试环境中代审批的人：发起人；流程以系统身份发起（发起人是系统用户，无法处理任务）时为
// 记录负责人 owner_id（提交记录、触发流程的人），没有时仍为发起人（第 6.20.4 节，第 19 章）。
func substituteTarget(row *approvalRow) uuid.UUID {
	if row.InitiatorID == contract.SystemUserID && row.Purpose.Record != nil {
		if s, ok := row.Purpose.Record["owner_id"].(string); ok {
			if id, err := uuid.Parse(s); err == nil && id != contract.SystemUserID {
				return id
			}
		}
	}
	return row.InitiatorID
}

// substituteOutsiders 返回与 ids 等长的切片：测试环境中不是成员（没有任何有效角色）的审批人对应原审批人 ID
// （改派给发起人，第 6.20.4 节），其余为 nil。正式版全为 nil。
func (e *Engine) substituteOutsiders(ctx context.Context, n store.AppNames, row *approvalRow, ids []uuid.UUID) ([]*uuid.UUID, error) {
	subs := make([]*uuid.UUID, len(ids))
	if !n.Env.IsTest() || e.d.Directory == nil {
		return subs, nil
	}
	for i, id := range ids {
		if id == row.InitiatorID || id == substituteTarget(row) {
			continue
		}
		u, err := e.d.Directory.UserInfo(ctx, n.Ref, id)
		if err != nil {
			return nil, fmt.Errorf("读取审批人在测试环境中的角色: %w", err)
		}
		if u == nil || len(u.Roles) == 0 {
			orig := id
			subs[i] = &orig
		}
	}
	return subs, nil
}
