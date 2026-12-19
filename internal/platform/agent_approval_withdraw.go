package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 审批过期回灌与撤回（第 20.3.4 节，ADR-296）。
//
//   - 任务在审批流（waiting_for.type = approval）上等满 TTL：ExpireWaitingTasks 先以 approval_expired 回灌模型（任务回 running），
//     再以系统身份撤回审批实例；回灌失败退回 blocked(timeout)，实例仍撤回。
//   - 等待审批流的任务进入终态：transitionTaskTx 在同一事务写撤回标记 used.approvalWithdraw，
//     维护任务 WithdrawPendingAgentApprovals 撤回实例并清除标记（失败保留、下轮重试）。

// AgentApprovalWithdrawer 以系统身份撤回 Agent 任务发起的审批实例（cmd 注入 workflow.Engine.WithdrawForAgent 的适配）。
// 实例不存在或已结束时应返回 nil（幂等）。
type AgentApprovalWithdrawer interface {
	WithdrawAgentApproval(ctx context.Context, app string, instanceID uuid.UUID, reason string) error
}

const (
	agentApprovalWithdrawKey = "approvalWithdraw"
	// ApprovalWithdrawExpired 是等待到期撤回的原因（写入应用审计）。
	ApprovalWithdrawExpired = "agent_expired"
	// ApprovalWithdrawTaskEnded 是任务进入终态撤回的原因。
	ApprovalWithdrawTaskEnded = "agent_task_ended"
)

var (
	agentApprovalWithdrawMu sync.RWMutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service），SetAgentApprovalWithdrawer(nil) 删除。
	agentApprovalWithdraws = map[*Service]AgentApprovalWithdrawer{}
)

// SetAgentApprovalWithdrawer 注入审批撤回器（cmd 接线；nil 表示不撤回，只回灌）。
func (s *Service) SetAgentApprovalWithdrawer(w AgentApprovalWithdrawer) {
	agentApprovalWithdrawMu.Lock()
	defer agentApprovalWithdrawMu.Unlock()
	if w == nil {
		delete(agentApprovalWithdraws, s)
		return
	}
	agentApprovalWithdraws[s] = w
}

func (s *Service) agentApprovalWithdrawer() AgentApprovalWithdrawer {
	agentApprovalWithdrawMu.RLock()
	defer agentApprovalWithdrawMu.RUnlock()
	return agentApprovalWithdraws[s]
}

type approvalWithdrawMarker struct {
	ApprovalID string `json:"approvalId"`
	App        string `json:"app"`
	Reason     string `json:"reason"`
}

// waitingApprovalAppTx 由等待中（最近一个回合里尚无结果）的工具调用的能力 ID 得出审批实例所属应用；得不出返回空串。
func (s *Service) waitingApprovalAppTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) (string, error) {
	turns, err := s.listTurnsTx(ctx, tx, taskID)
	if err != nil {
		return "", err
	}
	for i := len(turns) - 1; i >= 0; i-- {
		for _, c := range turns[i].ToolCalls {
			if !c.HasResult() {
				return appOfCapability(c.CapabilityID), nil
			}
		}
	}
	return "", nil
}

// markApprovalWithdrawTx 在任务从"等审批流"进入终态的迁移事务内写撤回标记（ADR-296 第 3 条）。
func (s *Service) markApprovalWithdrawTx(ctx context.Context, tx pgx.Tx, task *Task, to TaskState) error {
	if task.State != TaskWaitingApproval || task.WaitingFor == nil || task.WaitingFor.Type != WaitingApproval || !to.IsTerminal() {
		return nil
	}
	if _, err := uuid.Parse(task.WaitingFor.ID); err != nil {
		return nil
	}
	app, err := s.waitingApprovalAppTx(ctx, tx, task.ID)
	if err != nil || app == "" {
		return err
	}
	b, _ := json.Marshal(approvalWithdrawMarker{ApprovalID: task.WaitingFor.ID, App: app, Reason: ApprovalWithdrawTaskEnded})
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used, '{}'::jsonb), '{`+agentApprovalWithdrawKey+`}', $2::jsonb) WHERE id = $1`,
		task.ID, string(b)); err != nil {
		return fmt.Errorf("记录审批撤回标记: %w", err)
	}
	return nil
}

// WithdrawPendingAgentApprovals 维护：撤回终态任务遗留的审批实例并清除标记，返回成功撤回数（单条失败只记日志、下轮重试）。
func (s *Service) WithdrawPendingAgentApprovals(ctx context.Context, limit int) int {
	w := s.agentApprovalWithdrawer()
	if w == nil {
		return 0
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	type item struct {
		taskID uuid.UUID
		m      approvalWithdrawMarker
	}
	var items []item
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, used->'`+agentApprovalWithdrawKey+`' FROM platform.agent_task
WHERE used ? '`+agentApprovalWithdrawKey+`' ORDER BY updated_at ASC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x item
			var raw []byte
			if err := rows.Scan(&x.taskID, &raw); err != nil {
				return err
			}
			_ = json.Unmarshal(raw, &x.m)
			items = append(items, x)
		}
		return rows.Err()
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("扫描待撤回审批失败", "error", err)
		}
		return 0
	}
	done := 0
	for _, x := range items {
		inst, perr := uuid.Parse(x.m.ApprovalID)
		if perr == nil && x.m.App != "" {
			reason := x.m.Reason
			if reason == "" {
				reason = ApprovalWithdrawTaskEnded
			}
			if werr := w.WithdrawAgentApproval(ctx, x.m.App, inst, reason); werr != nil {
				if s.d.Logger != nil {
					s.d.Logger.Warn("撤回 Agent 任务遗留的审批失败（下轮重试）", "taskId", x.taskID.String(), "app", x.m.App, "error", werr)
				}
				continue
			}
			done++
		}
		// 已撤回或标记损坏：按标记内容清除（避免清掉并发写入的新标记）。
		if cerr := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = used - '`+agentApprovalWithdrawKey+`'
WHERE id = $1 AND COALESCE(used->'`+agentApprovalWithdrawKey+`'->>'approvalId', '') = $2`, x.taskID, x.m.ApprovalID)
			return err
		}); cerr != nil && s.d.Logger != nil {
			s.d.Logger.Warn("清除审批撤回标记失败", "taskId", x.taskID.String(), "error", cerr)
		}
	}
	return done
}

// withdrawExpiredApproval 在等待到期时撤回审批实例（尽力而为：失败写撤回标记交给维护重试）。
func (s *Service) withdrawExpiredApproval(ctx context.Context, taskID uuid.UUID, app string, inst uuid.UUID) {
	w := s.agentApprovalWithdrawer()
	if w == nil || app == "" {
		return
	}
	if err := w.WithdrawAgentApproval(ctx, app, inst, ApprovalWithdrawExpired); err == nil {
		return
	} else if s.d.Logger != nil {
		s.d.Logger.Warn("撤回到期审批失败（交给维护重试）", "taskId", taskID.String(), "app", app, "error", err)
	}
	b, _ := json.Marshal(approvalWithdrawMarker{ApprovalID: inst.String(), App: app, Reason: ApprovalWithdrawExpired})
	_ = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used, '{}'::jsonb), '{`+agentApprovalWithdrawKey+`}', $2::jsonb) WHERE id = $1`,
			taskID, string(b))
		return err
	})
}
