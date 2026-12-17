package workflow

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PushToChannels 在调用方事务中为一条已写入的站内通知入队渠道推送（platform.notification.send，
// 即流程的 notify 动作；cmd/zeokeel 适配为 platform.ChannelPusher）。key 标识这条通知，用于去重；
// 未配置渠道或出站客户端时不入队。
func (e *Engine) PushToChannels(ctx context.Context, tx pgx.Tx, n Notification, key string) error {
	if e.d.Channels == nil || e.d.HTTP == nil {
		return nil
	}
	chs, err := e.d.Channels.NotifyChannels(ctx)
	if err != nil {
		return fmt.Errorf("读取通知渠道: %w", err)
	}
	return enqueueChannelPushes(ctx, tx, "send:"+key, n, chs)
}
