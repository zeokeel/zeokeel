package botchannel

import (
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
)

// BotFactory 按渠道与凭据创建协议客户端。
type BotFactory func(ch Channel, cred Credentials) (imbot.Bot, error)

// FactoryConfig 是默认协议客户端的依赖；地址为空时用官方地址（测试指向 mock）。
type FactoryConfig struct {
	WS      imbot.Dialer
	HTTP    imbot.HTTPDoer
	Tokens  imbot.TenantTokener
	Version string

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
				KeepAlive: c.Heartbeat, Version: c.Version}, nil
		}
		return nil, fmt.Errorf("渠道层不负责 %s 渠道", ch.Kind)
	}
}
