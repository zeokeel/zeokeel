// Package botchannel 是企业机器人的渠道层（规格第 23.6.3、23.6.3.1 节，ADR-397～400）：
// 为每个启用的钉钉 / 飞书 / 企业微信渠道维持一条长连接（internal/outbound/imbot），断线退避重连，
// 把收到的消息去重、按"群聊只响应 @"过滤后交给问答服务（BotAnswerer，由 cmd/zeokeel 注入 platform 的实现），
// 再按渠道上限分条或流式回复；连接状态写回 bot_channel。
package botchannel

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// 由渠道层负责的渠道类型（网页嵌入、服务号由 r7embed 负责）。
const (
	KindWeCom    = "wecom"
	KindFeishu   = "feishu"
	KindDingTalk = "dingtalk"
)

// Kinds 是渠道层负责的全部渠道类型。
var Kinds = []string{KindWeCom, KindFeishu, KindDingTalk}

// 连接状态（与 bot_channel.status 一致；off 由管理员停用产生，渠道层不写）。
const (
	StatusPending   = "pending"
	StatusConnected = "connected"
	StatusError     = "error"
)

// Channel 是一个已启用的机器人渠道（机器人也已启用）。
type Channel struct {
	ID              uuid.UUID
	BotID           uuid.UUID
	BotName         string
	Kind            string
	EnterpriseAppID *uuid.UUID
	Config          map[string]string
	Secrets         map[string]string
	UpdatedAt       time.Time
}

// Credentials 是建立连接用的凭据：飞书 / 钉钉为应用的 App ID（Client ID）与 Secret，企业微信为智能机器人的 BotID 与 Secret。
type Credentials struct {
	AppID     string
	AppSecret string
	// Domain 是飞书的站点（"lark" 为国际版），其他渠道为空。
	Domain string
}

// ErrNoCredentials 表示渠道需要的企业应用凭据还没有配置。
var ErrNoCredentials = errors.New("还没有配置凭据")

// ErrDuplicate 表示问答服务判定这条消息已经回答过（不再回复）。
var ErrDuplicate = errors.New("这条消息已经回答过")

// Citation 是回答引用的知识库页面。Link 可为站内相对地址（渠道层按 Options.PublicURL 补全）。
type Citation struct {
	KBName string
	Title  string
	Path   string
	Link   string
}

// BotQuestion 是交给问答服务的一条提问。
type BotQuestion struct {
	BotID     uuid.UUID
	Channel   string
	PeerKey   string // 群聊 "group:<群 ID>"，单聊 "user:<对方 ID>"
	IsGroup   bool
	Text      string
	MessageID string
}

// BotReplySink 接收回答：Delta 为增量文字（流式），最后调用一次 Done（完整回答与引用）。
type BotReplySink interface {
	Delta(text string)
	Done(final string, citations []Citation)
}

// BotAnswerer 是问答服务（r7bot 的 platform.Service.BotAnswer，经 cmd/zeokeel 适配注入）。
// 返回 ErrDuplicate 时不调用 sink；其他错误时可能已调用 Done 给出提示。
type BotAnswerer interface {
	BotAnswer(ctx context.Context, q BotQuestion, sink BotReplySink) error
}

// ChannelSource 读取某种渠道下全部启用的配置（platform.Service.BotChannelsForKind）。
type ChannelSource interface {
	Channels(ctx context.Context, kind string) ([]Channel, error)
}

// CredentialSource 读取渠道需要的企业应用凭据；没有配置时返回 ErrNoCredentials（可包装）。
type CredentialSource interface {
	Credentials(ctx context.Context, ch Channel) (Credentials, error)
}

// StatusSink 回写连接状态（platform.Service.SetBotChannelStatus）。
type StatusSink interface {
	SetStatus(ctx context.Context, channelID uuid.UUID, status, lastError string) error
}

// Leases 让多个实例分配渠道：同一渠道同一时刻只由一个实例连接（ADR-398）。nil 表示单实例，全部认领。
type Leases interface {
	// Claim 认领或续约 ids 中可认领的渠道（未被占用、已过期或本来就是自己的），返回认领成功的。
	Claim(ctx context.Context, ids []uuid.UUID, owner string, until time.Time) ([]uuid.UUID, error)
	// Release 释放自己持有的租约。
	Release(ctx context.Context, ids []uuid.UUID, owner string) error
}
