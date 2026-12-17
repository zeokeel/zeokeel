package main

// 本文件装配企业微信、钉钉、飞书（ADR-083、084、085）：厂商协议客户端（internal/outbound/imapi）供 auth 的扫码 /
// 客户端内免登、orgsync 的飞书通讯录同步与 workflow 的个人工作通知使用；workflow.IMDirectory 由 platform 实现
// （workflow → platform 注入边，第 3.3 节）。

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// newIMClients 以出站客户端创建 IM 协议客户端；未配置出站客户端时为 nil（不支持 IM 登录、同步与工作通知）。
func newIMClients(env *serveEnv) *imapi.Clients {
	if env.outbound == nil {
		return nil
	}
	return imapi.New(env.outbound)
}

// imPublicURL 是工作通知链接的站点地址（server.public_url，去掉末尾斜杠）。
func imPublicURL(env *serveEnv) string { return strings.TrimRight(env.cfg.Server.PublicURL, "/") }

// imDirectory 以 platform.Service.IMTargets 实现 workflow.IMDirectory。
type imDirectory struct{ p *platform.Service }

var _ workflow.IMDirectory = imDirectory{}

func (d imDirectory) IMTargets(ctx context.Context, users []uuid.UUID) ([]workflow.IMTarget, error) {
	ts, err := d.p.IMTargets(ctx, users)
	if err != nil {
		return nil, err
	}
	out := make([]workflow.IMTarget, 0, len(ts))
	for _, t := range ts {
		out = append(out, workflow.IMTarget{IdPID: t.IdPID.String(), Kind: t.Kind, ClientID: t.ClientID, AgentID: t.AgentID,
			Domain: t.Domain, Secret: t.Secret, Kinds: t.Kinds, Users: t.Users})
	}
	return out, nil
}
