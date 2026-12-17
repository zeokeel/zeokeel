package main

import "context"

// taskAPITokenExpiry 是访问令牌到期提醒的系统定时任务名（第 11.6 节，ADR-080）。
const taskAPITokenExpiry = "api_token_expiry_notice"

// apiTokenNotifier 由 *platform.Service 实现。
type apiTokenNotifier interface {
	NotifyExpiringAPITokens(ctx context.Context) error
}

// apiTokenExpiryHook 返回每天 09:00 的到期提醒任务：6–7 天后到期的令牌给本人发站内通知。
func apiTokenExpiryHook(n apiTokenNotifier) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if n == nil {
			return nil
		}
		return n.NotifyExpiringAPITokens(ctx)
	}
}
