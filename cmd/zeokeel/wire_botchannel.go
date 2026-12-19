package main

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/botchannel"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 企业机器人的钉钉 / 飞书 / 企业微信长连接渠道（第 23.6.3.1 节，ADR-397～400）：
//   - botchannel → platform 注入边：渠道配置、企业应用凭据、状态回写、问答都经本文件的适配器调用 platform.Service；
//   - 协议客户端 internal/outbound/imbot 经平台唯一的出站客户端连接；
//   - 含 worker 角色的实例维持连接（租约保证同一渠道只连一处）；连接状态与"测试连接"两个能力每个实例都注册。

// botChannelAppItem 是渠道读取凭据的企业应用（凭据项）。
func botChannelAppItem(kind string) string {
	switch kind {
	case botchannel.KindWeCom:
		return platform.EnterpriseAppWeComBot
	case botchannel.KindFeishu:
		return platform.EnterpriseAppFeishu
	}
	return platform.EnterpriseAppDingTalk
}

// botChannelCredentials 从企业应用凭据中取渠道需要的部分；没有配置时返回 botchannel.ErrNoCredentials。
func botChannelCredentials(kind string, sec *platform.EnterpriseAppSecret) (botchannel.Credentials, error) {
	if sec == nil {
		return botchannel.Credentials{}, botchannel.ErrNoCredentials
	}
	var c botchannel.Credentials
	if kind == botchannel.KindWeCom {
		c = botchannel.Credentials{AppID: sec.BotID, AppSecret: sec.BotSecret}
	} else {
		c = botchannel.Credentials{AppID: sec.AppID, AppSecret: sec.Secret, Domain: sec.Domain}
	}
	if strings.TrimSpace(c.AppID) == "" || c.AppSecret == "" {
		return botchannel.Credentials{}, botchannel.ErrNoCredentials
	}
	return c, nil
}

func botChannelFromConfig(c platform.BotChannelConfig) botchannel.Channel {
	return botchannel.Channel{ID: c.ID, BotID: c.BotID, BotName: c.BotName, Kind: c.Kind, EnterpriseAppID: c.EnterpriseAppID,
		Config: c.Config, Secrets: c.Secrets, UpdatedAt: c.UpdatedAt}
}

// botSinkAdapter 把 platform 的回答回调转成渠道层的。
type botSinkAdapter struct{ s botchannel.BotReplySink }

func (a botSinkAdapter) Delta(text string) { a.s.Delta(text) }

func (a botSinkAdapter) Done(final string, cites []platform.BotCitation) {
	out := make([]botchannel.Citation, 0, len(cites))
	for _, c := range cites {
		out = append(out, botchannel.Citation{KBName: c.KBName, Title: c.Title, Path: c.Path, Link: c.Link})
	}
	a.s.Done(final, out)
}

func botAnswerErr(err error) error {
	if errors.Is(err, platform.ErrBotDuplicateMessage) {
		return botchannel.ErrDuplicate
	}
	return err
}

// botChannelPlatform 以 platform.Service 实现渠道层的 ChannelSource / CredentialSource / StatusSink / BotAnswerer。
type botChannelPlatform struct{ p *platform.Service }

var (
	_ botchannel.ChannelSource    = botChannelPlatform{}
	_ botchannel.CredentialSource = botChannelPlatform{}
	_ botchannel.StatusSink       = botChannelPlatform{}
	_ botchannel.BotAnswerer      = botChannelPlatform{}
)

func (b botChannelPlatform) Channels(ctx context.Context, kind string) ([]botchannel.Channel, error) {
	cs, err := b.p.BotChannelsForKind(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]botchannel.Channel, 0, len(cs))
	for _, c := range cs {
		out = append(out, botChannelFromConfig(c))
	}
	return out, nil
}

func (b botChannelPlatform) Credentials(ctx context.Context, ch botchannel.Channel) (botchannel.Credentials, error) {
	sec, err := b.p.BotChannelAppCredentials(ctx, botChannelAppItem(ch.Kind))
	if err != nil {
		return botchannel.Credentials{}, err
	}
	return botChannelCredentials(ch.Kind, sec)
}

func (b botChannelPlatform) SetStatus(ctx context.Context, id uuid.UUID, status, lastError string) error {
	return b.p.SetBotChannelStatus(ctx, id, status, lastError)
}

func (b botChannelPlatform) BotAnswer(ctx context.Context, q botchannel.BotQuestion, sink botchannel.BotReplySink) error {
	return botAnswerErr(b.p.BotAnswer(ctx, platform.BotQuestion{BotID: q.BotID, Channel: q.Channel, PeerKey: q.PeerKey,
		IsGroup: q.IsGroup, Text: q.Text, MessageID: q.MessageID}, botSinkAdapter{sink}))
}

// botChannels 返回（必要时创建）渠道管理器；平台或出站客户端未就绪时为 nil。
func (w *wiring) botChannels() *botchannel.Manager {
	if w == nil || w.platform == nil || w.env == nil || w.env.outbound == nil {
		return nil
	}
	w.botChOnce.Do(func() {
		env := w.env
		ob := env.outbound
		api := imapi.New(ob)
		d := botchannel.Deps{Channels: botChannelPlatform{w.platform}, Creds: botChannelPlatform{w.platform},
			Answerer: botChannelPlatform{w.platform}, Status: botChannelPlatform{w.platform},
			Factory: botchannel.NewFactory(botchannel.FactoryConfig{WS: ob, HTTP: ob, Tokens: api.Feishu, DingTokens: api.DingTalk,
				Version: readBuildInfo().Version})}
		if w.pools != nil {
			d.Leases = botchannel.NewPGStore(w.pools.Runtime)
		}
		o := botchannel.Options{InstanceID: w.instanceID.String(), Logger: env.log}
		if env.cfg != nil {
			o.PublicURL = env.cfg.Server.PublicURL
		}
		w.botCh = botchannel.New(d, o)
	})
	return w.botCh
}

// botChannelSpecs 返回渠道连接状态与测试连接能力（platform.bot.channel.connection.*）。
func (w *wiring) botChannelSpecs() []contract.CapabilitySpec {
	m := w.botChannels()
	if m == nil || w.pools == nil {
		return nil
	}
	return botchannel.Specs(m, botchannel.NewPGStore(w.pools.Runtime))
}

// setupBotChannels 在含 worker 角色的实例上维持钉钉 / 飞书 / 企业微信渠道的连接。
func setupBotChannels(w *wiring, env *serveEnv) {
	if env == nil || env.cfg == nil || env.spawn == nil || !slices.Contains(env.cfg.Server.Roles, config.RoleWorker) {
		return
	}
	m := w.botChannels()
	if m == nil {
		return
	}
	env.spawn("bot-channels", m.Run)
	if env.log != nil {
		env.log.Info("机器人渠道（钉钉 / 飞书 / 企业微信）连接服务已启动")
	}
}
