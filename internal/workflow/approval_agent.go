package workflow

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// WithdrawForAgent 以系统身份撤回 Agent 任务发起、仍在进行中的审批实例（ADR-296）：
// 任务等待审批到期（reason = agent_expired）或任务进入终态（reason = agent_task_ended）时由平台调用。
// 与发起人撤回（Withdraw）不同：不校验发起人与 allow_withdraw，也不受"已有审批人决定"限制；
// 实例不存在或已结束时为空操作（幂等）。不回调 ApprovalFinished（任务已不再等待该审批）。
func (e *Engine) WithdrawForAgent(ctx context.Context, app string, instanceID uuid.UUID, reason string) error {
	return appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		row, err := lockApproval(ctx, tx, n, instanceID)
		if err != nil {
			if contract.AsError(err).Code == contract.CodeNotFound {
				return nil
			}
			return err
		}
		if row.Status != ApprovalRunning && row.Status != ApprovalSuspended {
			return nil
		}
		def, err := e.approvalDefsFor(ctx, app, row)
		if err != nil {
			return err
		}
		e.audit(ctx, tx, n, row, "approval.withdraw", map[string]any{"reason": reason, "by": "system"})
		return e.finishApproval(ctx, tx, n, nil, def, row, ApprovalWithdrawn)
	})
}
