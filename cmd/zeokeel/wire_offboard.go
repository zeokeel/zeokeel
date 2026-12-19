package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// taskAgentOffboard 是离职员工助理数据清理的系统定时任务名（第 21.17.3 节，ADR-476）：
// 停止离职员工的助理任务，离职满保留期后删除其个人助理内容。
const taskAgentOffboard = "agent_offboard_purge"

// agentOffboardPurger 由 *platform.Service 实现。
type agentOffboardPurger interface {
	PurgeOffboardedAgentData(ctx context.Context) (platform.OffboardPurgeResult, error)
}

// agentOffboardHook 返回离职清理任务（每 10 分钟一次，停止任务要及时；删除按天数判定，重复执行无副作用）。
func agentOffboardHook(p agentOffboardPurger, log *slog.Logger) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if p == nil {
			return nil
		}
		res, err := p.PurgeOffboardedAgentData(ctx)
		if err != nil {
			return fmt.Errorf("离职员工助理数据清理: %w", err)
		}
		if log != nil && res.TasksStopped+res.UsersPurged > 0 {
			log.Info("离职员工助理数据清理完成", "tasksStopped", res.TasksStopped, "usersPurged", res.UsersPurged)
		}
		return nil
	}
}
