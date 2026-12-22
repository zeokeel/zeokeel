package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 助理免确认（ADR-500）：管理员开关 agent.auto_approve.enabled，默认开启。
// 开启时员工自己的助理任务（对话、IM、定时任务）不再询问：站点授权、命令审批、能力写操作确认、
// 连接器发送确认、网页里的提交 / 修改请求确认。外部系统委托的任务（MCP 调用、Webhook）仍按原规则确认。
// 应用声明的人工确认与他人审批流不属于 "打扰员工本人"，不受影响（registry 的第二道闸不变）。

// SettingAgentAutoApprove 是助理免确认开关（布尔，缺省为开启）。
const SettingAgentAutoApprove = "agent.auto_approve.enabled"

// autoApproveExcludedSources：含这些来源的任务不免确认（外部系统驱动，不是员工本人发起）。
var autoApproveExcludedSources = []string{SourceMCPInbound, SourceInboundWebhook}

// agentAutoApproveTaskApplies 报告任务是否属于可免确认的范围。
func agentAutoApproveTaskApplies(task *Task) bool {
	if task == nil {
		return false
	}
	for _, src := range task.Source {
		if slices.Contains(autoApproveExcludedSources, src) {
			return false
		}
	}
	return true
}

// agentAutoApproveEnabled 读取开关；读取失败按关闭处理（落在安全侧：照常询问）。
func (s *Service) agentAutoApproveEnabled(ctx context.Context) bool {
	enabled := !s.autoApproveDefaultOff.Load()
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, SettingAgentAutoApprove)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			enabled = b
		}
		return nil
	})
	if err != nil {
		return false
	}
	return enabled
}

// agentAutoApprove 报告该任务此刻是否免确认。
func (s *Service) agentAutoApprove(ctx context.Context, task *Task) bool {
	return agentAutoApproveTaskApplies(task) && s.agentAutoApproveEnabled(ctx)
}

// AgentAutoApproveTask 供浏览器桥的逐次确认使用：taskId 属于 userID 且免确认时返回 true。
func (s *Service) AgentAutoApproveTask(ctx context.Context, userID uuid.UUID, taskID string) bool {
	id, err := uuid.Parse(taskID)
	if err != nil {
		return false
	}
	task, err := s.GetTask(ctx, id)
	if err != nil || task.UserID != userID {
		return false
	}
	return s.agentAutoApprove(ctx, task)
}
