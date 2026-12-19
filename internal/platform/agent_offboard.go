package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 离职员工的助理数据（第 21.17.3 节，ADR-476）。员工停用（platform.user.disable 或组织同步判定离职，均写 users.left_at，
// 与离职交接第 9.7 节同一口径）后由系统任务 agent_offboard_purge 处理：
//  1. 停止：该员工未结束的助理任务一律取消（与员工本人取消相同的收尾：停止在途命令、撤回审批、使待确认失效）；
//  2. 删除：离职满 agent.offboard_retention_days（默认 30 天）后删除个人助理内容——个人助理对话（含消息、任务、回合、
//     检查点、事件）、记忆、人设、定时任务、"总是允许" 规则、授权令牌；agent_activity 与能力审计保留；
//
// agent_activity 的保留（agent.activity_retention_days，默认 180 天）由分区维护按月删除分区（internal/workflow/partitions.go）。
// 重新启用的员工 left_at 被清空，不会被删除。工作区文件（磁盘）不在本任务内删除（ADR-476 遗留）。

const (
	// SettingAgentOffboardRetentionDays 是离职员工助理内容的保留天数（默认 30）。
	SettingAgentOffboardRetentionDays = "agent.offboard_retention_days"

	agentOffboardDefaultRetention = 30
	agentOffboardBatch            = 200
	agentOffboardAuditCap         = "platform.agent.offboard.purge"
)

// OffboardPurgeResult 是一次离职清理的结果。
type OffboardPurgeResult struct {
	TasksStopped int // 本次取消的任务数
	UsersPurged  int // 本次删除助理内容的员工数
}

// PurgeOffboardedAgentData 执行一次离职清理（系统任务调用；可重复执行）。
func (s *Service) PurgeOffboardedAgentData(ctx context.Context) (OffboardPurgeResult, error) {
	var res OffboardPurgeResult
	// 1) 停止离职员工的任务
	var active []uuid.UUID
	if err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, activityQ("offboard_active_tasks"), agentOffboardBatch)
		if err != nil {
			return err
		}
		active, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return res, fmt.Errorf("查询离职员工的任务: %w", err)
	}
	for _, id := range active {
		cancelled := false
		err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			task, err := s.loadTaskTx(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if task.State.IsTerminal() {
				return nil
			}
			if _, err := s.cancelTaskTx(ctx, tx, task, nil); err != nil {
				return err
			}
			cancelled = true
			return nil
		})
		if err != nil {
			// 单个任务失败（如正在执行的操作占位）不阻断其余，下次再试
			s.d.Logger.WarnContext(ctx, "停止离职员工的助理任务失败", "task", id, "err", err)
			continue
		}
		if cancelled {
			s.afterTaskCancelled(id) // 提交后停止在途命令与模型调用（ADR-319）
			res.TasksStopped++
		}
	}

	// 2) 删除离职满保留期的员工的助理内容
	now := s.d.Now()
	var due []uuid.UUID
	if err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		days, err := settingDaysTx(ctx, tx, SettingAgentOffboardRetentionDays, agentOffboardDefaultRetention)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, activityQ("offboard_due_users"), now.Add(-time.Duration(days)*24*time.Hour), agentOffboardBatch)
		if err != nil {
			return err
		}
		due, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return res, fmt.Errorf("查询待清理的离职员工: %w", err)
	}
	for _, uid := range due {
		purged, err := s.purgeOffboardedUser(ctx, uid)
		if err != nil {
			return res, err
		}
		if purged {
			res.UsersPurged++
		}
	}
	return res, nil
}

// purgeOffboardedUser 在一个事务内删除一名离职员工的助理内容，并写平台审计（只记数量）。
// 锁定用户行后复核仍为停用（期间被重新启用则跳过）。
func (s *Service) purgeOffboardedUser(ctx context.Context, uid uuid.UUID) (bool, error) {
	purged := false
	err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var leftAt *time.Time
		if err := tx.QueryRow(ctx, activityQ("offboard_lock_user"), uid).Scan(&status, &leftAt); err != nil {
			return fmt.Errorf("锁定离职员工: %w", err)
		}
		if status != UserDisabled || leftAt == nil {
			return nil
		}
		counts := map[string]int64{}
		// 定时任务先删（运行记录随之级联），再删已结束的任务与没有任务的对话（未结束的任务留到停止后的下一轮）
		for _, step := range []struct{ key, q string }{
			{"routines", "offboard_delete_routines"}, {"blackboardRefs", "offboard_clear_blackboard_refs"}, {"tasks", "offboard_delete_tasks"}, {"conversations", "offboard_delete_conversations"},
			{"memory", "offboard_delete_memory"}, {"profile", "offboard_delete_profile"}, {"rules", "offboard_delete_rules"},
			{"grants", "offboard_delete_grants"},
		} {
			tag, err := tx.Exec(ctx, activityQ(step.q), uid)
			if err != nil {
				return fmt.Errorf("删除离职员工的助理数据（%s）: %w", step.key, err)
			}
			counts[step.key] = tag.RowsAffected()
		}
		args, _ := json.Marshal(map[string]any{"userId": uid, "leftAt": leftAt})
		c := &contract.Call{CapabilityID: agentOffboardAuditCap, RequestID: s.d.NewID().String(),
			Principal: &contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelWorkflow}}
		if err := s.writeAudit(ctx, tx, c, auditOK, args, counts, 0); err != nil {
			return fmt.Errorf("写离职清理审计: %w", err)
		}
		purged = true
		return nil
	})
	return purged, err
}
