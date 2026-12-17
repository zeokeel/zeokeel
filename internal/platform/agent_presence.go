package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 员工 "正在看这个对话" 的判定（第 21.11 节，ADR-427）。
//
// 对话页（控制台与手机）在任务未结束时总是开着该任务的事件流（platform.agent.task.events，SSE）。本人打开流即登记
// 一行在场记录（platform.agent_conversation_presence，迁移 0059），流存续期间每 presenceRefresh 续期，流结束删除；
// 任务完成 / 失败 / 暂停时若本人对该对话有 presenceTTL 内续期过的记录，就不写 agent_task 通知。
// 记录在库里而不是进程内存：执行任务的实例与持有 SSE 的实例往往不是同一个。
const (
	presenceRefresh = 20 * time.Second
	presenceTTL     = 60 * time.Second
)

// touchConversationPresence 登记或续期一条事件流的在场记录。
func (s *Service) touchConversationPresence(ctx context.Context, streamID, user, conv uuid.UUID) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, agentNotifyQ("presence_touch"), streamID, user, conv, s.d.Now()); err != nil {
			return fmt.Errorf("登记对话在场: %w", err)
		}
		return nil
	})
}

// clearConversationPresence 删除一条事件流的在场记录（流结束时调用；失败只记日志，记录会自然过期）。
func (s *Service) clearConversationPresence(ctx context.Context, streamID uuid.UUID) {
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, agentNotifyQ("presence_clear"), streamID)
		return err
	})
	if err != nil {
		s.d.Logger.Warn("清除对话在场记录失败", "stream", streamID, "err", err)
	}
}

// conversationPresentTx 判断本人此刻是否在看这个对话（at 为任务迁移时间）。
func conversationPresentTx(ctx context.Context, tx pgx.Tx, user, conv uuid.UUID, at time.Time) (bool, error) {
	if conv == uuid.Nil {
		return false, nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, agentNotifyQ("presence_active"), conv, user, at.Add(-presenceTTL)).Scan(&ok); err != nil {
		return false, fmt.Errorf("判断对话在场: %w", err)
	}
	return ok, nil
}
