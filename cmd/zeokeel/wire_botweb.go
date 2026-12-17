package main

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/botweb"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 企业机器人的网页嵌入与微信服务号入口（第 23.6.3.2 节，ADR-409～412）：
//   - botweb（第 1 层）→ platform 注入边：渠道信息、问答、赞踩、状态回写都经本文件的适配器调用 platform.Service；
//   - 服务号客服消息经平台唯一的出站客户端（wxmp.Client 缓存访问令牌，进程内只有一个）。

// botWebErr 把 platform 的错误转换为 botweb 的。
func botWebErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, platform.ErrBotDuplicateMessage) {
		return botweb.ErrDuplicate
	}
	if ce := contract.AsError(err); ce != nil {
		switch ce.Code {
		case contract.CodeNotFound:
			return errors.Join(botweb.ErrNotFound, err)
		case contract.CodeUnavailable:
			return errors.Join(botweb.ErrUnavailable, err)
		}
	}
	return err
}

func botWebTarget(t platform.BotWebTarget) botweb.WebTarget {
	return botweb.WebTarget{ChannelID: t.ChannelID, BotID: t.BotID, Name: t.Name, Avatar: t.Avatar, Intro: t.Intro, Greeting: t.Greeting,
		Internal: t.Audience != "external", BotEnabled: t.BotEnabled, ChannelEnabled: t.ChannelEnabled}
}

func botMPTarget(t platform.BotMPTarget) botweb.MPTarget {
	return botweb.MPTarget{ChannelID: t.ChannelID, BotID: t.BotID, Name: t.Name, Greeting: t.Greeting, Internal: t.Audience != "external",
		Token: t.Token, AESKey: t.AESKey, AppID: t.AppID, AppSecret: t.AppSecret, BotEnabled: t.BotEnabled, ChannelEnabled: t.ChannelEnabled}
}

// botWebSink 把 platform 的回答回调转成 botweb 的（带上回答的消息 ID，供赞踩）。
type botWebSink struct {
	s  botweb.Sink
	id uuid.UUID
}

func (a *botWebSink) Delta(text string)            { a.s.Delta(text) }
func (a *botWebSink) Answered(messageID uuid.UUID) { a.id = messageID }
func (a *botWebSink) Done(final string, cites []platform.BotCitation) {
	out := make([]botweb.Citation, 0, len(cites))
	for _, c := range cites {
		out = append(out, botweb.Citation{KBName: c.KBName, Title: c.Title, Link: c.Link})
	}
	a.s.Done(final, out, a.id)
}

// botWebPlatform 以 platform.Service 实现 botweb.Bots。
type botWebPlatform struct{ p *platform.Service }

var _ botweb.Bots = botWebPlatform{}

func (b botWebPlatform) WebByKey(ctx context.Context, key string) (botweb.WebTarget, error) {
	t, err := b.p.BotWebByKey(ctx, key)
	return botWebTarget(t), botWebErr(err)
}

func (b botWebPlatform) MPChannel(ctx context.Context, botID uuid.UUID) (botweb.MPTarget, error) {
	t, err := b.p.BotMPChannel(ctx, botID)
	return botMPTarget(t), botWebErr(err)
}

func (b botWebPlatform) Answer(ctx context.Context, q botweb.Question, sink botweb.Sink) error {
	return botWebErr(b.p.BotAnswer(ctx, platform.BotQuestion{BotID: q.BotID, Channel: q.Channel, PeerKey: q.PeerKey, IsGroup: q.IsGroup,
		Text: q.Text, MessageID: q.MessageID}, &botWebSink{s: sink}))
}

func (b botWebPlatform) Feedback(ctx context.Context, botID, messageID uuid.UUID, value int) error {
	return botWebErr(b.p.BotFeedback(ctx, botID, messageID, value))
}

func (b botWebPlatform) SetStatus(ctx context.Context, channelID uuid.UUID, status, reason string) error {
	return b.p.SetBotChannelStatus(ctx, channelID, status, reason)
}

// botWebHandler 返回 /bot/ 入口；平台未就绪时为 nil（不挂载）。
func (w *wiring) botWebHandler(ctx context.Context, env *serveEnv) *botweb.Handler {
	if w == nil || w.platform == nil {
		return nil
	}
	o := botweb.Options{Bots: botWebPlatform{w.platform}, PlainText: platform.BotPlainTextParts, BaseContext: ctx}
	if env != nil {
		if env.cfg != nil {
			o.PublicURL = env.cfg.Server.PublicURL
			o.TrustedProxies = parsePrefixes(env.cfg.Server.TrustedProxies)
		}
		if env.outbound != nil {
			o.Sender = &wxmp.Client{HTTP: env.outbound}
		}
		o.Logger = env.log
	}
	return botweb.New(o)
}
