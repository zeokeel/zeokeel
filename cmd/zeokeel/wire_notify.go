package main

// 本文件接入通知渠道（企业微信、钉钉、飞书机器人，平台设置 notify.channels）：流程 notify 动作、审批待办等
// 经 workflow 的 notify.deliver 写站内信、发邮件（mail.*），并按渠道推送（notify.channel 任务）。

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// channelConfigs 是 platform.Service 中读取通知渠道的部分。
type channelConfigs interface {
	NotifyChannels(ctx context.Context) ([]platform.NotifyChannelConfig, error)
}

// notifyChannelSource 实现 workflow.ChannelSource。
type notifyChannelSource struct{ p channelConfigs }

func (s notifyChannelSource) NotifyChannels(ctx context.Context) ([]workflow.NotifyChannel, error) {
	chs, err := s.p.NotifyChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]workflow.NotifyChannel, 0, len(chs))
	for _, c := range chs {
		out = append(out, workflow.NotifyChannel{Name: c.Name, Type: c.Type, URL: c.URL, Secret: c.Secret, Kinds: c.Kinds})
	}
	return out, nil
}

// channelPushEngine 是 workflow.Engine 中渠道推送的部分。
type channelPushEngine interface {
	PushToChannels(ctx context.Context, tx pgx.Tx, n workflow.Notification, key string) error
}

// lateChannelPusher 实现 platform.ChannelPusher（platform.notification.send 写入站内信后按渠道推送）；
// 流程引擎在 platform 之后创建，调用时取得，未就绪时跳过。
type lateChannelPusher struct{ eng func() channelPushEngine }

func (l lateChannelPusher) PushToChannels(ctx context.Context, tx pgx.Tx, n platform.SentNotification) error {
	e := l.eng()
	if e == nil {
		return nil
	}
	return e.PushToChannels(ctx, tx, workflow.Notification{App: n.App, Kind: n.Kind, Title: n.Title, Body: n.Body}, n.ID)
}

// channelPusher 是注入 platform.Deps.Channels 的适配器。
func (w *wiring) channelPusher() lateChannelPusher {
	return lateChannelPusher{func() channelPushEngine {
		if w.wf == nil {
			return nil
		}
		return w.wf
	}}
}

// personalPusher 实现 platform.PersonalPusher：平台已写入站内通知的个人通知（助理在等你，ADR-244）
// 入队 notify.deliver（InAppWritten），按本人偏好推送 IM 工作通知与邮件。
type personalPusher struct {
	enqueue func(ctx context.Context, tx store.DBTX, n workflow.Notification, key string) error
}

func (p personalPusher) PushPersonal(ctx context.Context, tx pgx.Tx, n platform.PersonalNotification) error {
	return p.enqueue(ctx, tx, workflow.Notification{Users: []uuid.UUID{n.User}, Kind: n.Kind, Title: n.Title, Body: n.Body,
		Link: n.Link, InAppWritten: true}, n.Key)
}
