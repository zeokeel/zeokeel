package botchannel

import (
	"fmt"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
)

// ConfigDingTalkCardTemplate 是钉钉渠道配置中 AI 卡片模板 ID 的键（为空时不用 AI 卡片）。
const ConfigDingTalkCardTemplate = "aiCardTemplateId"

// BotFactory 按渠道与凭据创建协议客户端。
type BotFactory func(ch Channel, cred Credentials) (imbot.Bot, error)

// FactoryConfig 是默认协议客户端的依赖；地址为空时用官方地址（测试指向 mock）。
type FactoryConfig struct {
	WS     imbot.Dialer
	HTTP   imbot.HTTPDoer
	Tokens imbot.TenantTokener
	// DingTokens 取钉钉应用 accessToken（AI 卡片接口用，*imapi.DingTalk 满足）。
	DingTokens imbot.DingTokener
	Version    string

	WeComURL        string
	FeishuBaseURL   string
	DingTalkBaseURL string
	// Heartbeat 非 0 时覆盖三家的心跳间隔（测试用）。
	Heartbeat time.Duration
}

// NewFactory 返回默认的协议客户端工厂。
func NewFactory(c FactoryConfig) BotFactory {
	return func(ch Channel, cred Credentials) (imbot.Bot, error) {
		switch ch.Kind {
		case KindWeCom:
			return &imbot.WeCom{WS: c.WS, URL: c.WeComURL, BotID: cred.AppID, Secret: cred.AppSecret, Heartbeat: c.Heartbeat}, nil
		case KindFeishu:
			return &imbot.Feishu{WS: c.WS, HTTP: c.HTTP, Tokens: c.Tokens, BaseURL: c.FeishuBaseURL, Domain: cred.Domain,
				AppID: cred.AppID, AppSecret: cred.AppSecret, PingInterval: c.Heartbeat}, nil
		case KindDingTalk:
			return &imbot.DingTalk{WS: c.WS, HTTP: c.HTTP, APIBaseURL: c.DingTalkBaseURL, ClientID: cred.AppID, ClientSecret: cred.AppSecret,
				KeepAlive: c.Heartbeat, Version: c.Version,
				// 渠道配置填了 AI 卡片模板 ID 时流式回复（ADR-477），否则一次性回复 Markdown。
				CardTemplateID: strings.TrimSpace(ch.Config[ConfigDingTalkCardTemplate]), RobotCode: strings.TrimSpace(ch.Config["robotCode"]),
				Tokens: c.DingTokens}, nil
		}
		return nil, fmt.Errorf("渠道层不负责 %s 渠道", ch.Kind)
	}
}
