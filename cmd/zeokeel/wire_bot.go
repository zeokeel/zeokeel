package main

import (
	"context"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 企业机器人（第 23 章 6.2，ADR-391～396）的接线：机器人指定模型时按模型 key 冻结接入配置；
// 企业应用页的「用于：机器人」统计由机器人渠道提供。渠道适配器（r7channel / r7embed）调用 platform.Service.BotAnswer。

var _ platform.AgentBillingBindingKey = (*agentBillingModel)(nil)

// BillingBindingKey 实现 platform.AgentBillingBindingKey：按「AI 模型」页保存的模型 key 解析并冻结（机器人指定模型）。
func (b *agentBillingModel) BillingBindingKey(ctx context.Context, key string) (string, any, error) {
	if b == nil || b.settings == nil {
		return "", nil, nil
	}
	raw, err := b.settings.AssistantSettings(assistant.WithModelKey(ctx, key))
	if err != nil {
		return "", nil, err
	}
	resolved, rerr := raw.Resolve()
	if rerr != nil {
		return "", nil, fmt.Errorf("机器人模型配置不可用: %w", rerr)
	}
	return resolved.Model, resolved, nil
}

// wireBot 把机器人渠道的企业应用使用数接到企业应用页（r7connfw 的 SetEnterpriseAppBotUsage）。
func wireBot(p *platform.Service) {
	p.SetEnterpriseAppBotUsage(platform.BotEnterpriseAppUsageTx)
}
