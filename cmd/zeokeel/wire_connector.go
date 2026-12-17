package main

// 本文件装配企业应用与连接器框架（第 23.5.1.1、23.6.1.1 节，ADR-381～385）：
// connectors.dir 注入 platform（目录同步、沙箱只读挂载）；企业应用"检查连通性"用 imapi 换取访问令牌。
// 飞书、钉钉、企业微信三个命令行连接器的驱动（凭据注入、平台内授权、结果判定）在此登记（ADR-401～404），并开启对外发送闸门（ADR-405）。

import (
	"context"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
)

func wireConnectors(p *platform.Service, env *serveEnv) {
	p.SetConnectorsDir(env.cfg.Connectors.Dir)
	c := newIMClients(env)
	if c != nil {
		p.SetEnterpriseAppProber(enterpriseAppProber{c: c})
	}
	registerCLIConnectorDrivers(p, c)
}

// registerCLIConnectorDrivers 登记三个命令行连接器的驱动；c 为空（没有出站客户端）时企业微信换不到令牌，调用时提示连不上。
func registerCLIConnectorDrivers(p *platform.Service, c *imapi.Clients) {
	p.RegisterConnectorDriver("lark", platform.NewLarkConnectorDriver(p))
	p.RegisterConnectorDriver("dingtalk", platform.NewDingTalkConnectorDriver(p))
	var tokens platform.WeComBotTokenSource
	if c != nil {
		tokens = c.WeCom
	}
	p.RegisterConnectorDriver("wecom", platform.NewWeComConnectorDriver(tokens, time.Hour))
	p.EnableConnectorSend() // 对外发送闸门 connector_send 与批量确认执行器（第 23.5.4 节，ADR-405～408）
}

// enterpriseAppProber 用应用凭据换取访问令牌（企业微信 gettoken、钉钉 accessToken、飞书 tenant_access_token）。
type enterpriseAppProber struct{ c *imapi.Clients }

func (e enterpriseAppProber) ProbeEnterpriseApp(ctx context.Context, s platform.EnterpriseAppSecret) error {
	var err error
	switch s.Kind {
	case platform.EnterpriseAppWeCom:
		_, err = e.c.WeCom.AccessToken(ctx, s.AppID, s.Secret)
	case platform.EnterpriseAppDingTalk:
		_, err = e.c.DingTalk.AccessToken(ctx, s.AppID, s.Secret)
	case platform.EnterpriseAppFeishu:
		_, err = e.c.Feishu.TenantToken(ctx, s.Domain, s.AppID, s.Secret)
	default:
		return fmt.Errorf("不支持检查的企业应用类型 %q", s.Kind)
	}
	return err
}
