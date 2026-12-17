package main

import (
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// authOptions 是认证服务的装配选项：上游 OIDC 与企业微信 / 钉钉 / 飞书登录经出站客户端（wire_im.go，ADR-083）；
// 按 server.trusted_proxies 识别客户端 IP（登录限流、会话 ip，第 15.1.2 节，ADR-089）。
func (w *wiring) authOptions(env *serveEnv) auth.Options {
	cfg := env.cfg
	return auth.Options{DB: w.pools.Runtime, Keyring: w.keyring, Signer: w.signer,
		PublicURL:   strings.TrimRight(cfg.Server.PublicURL, "/"),
		IdleTimeout: cfg.Security.SessionIdleTimeout, AbsoluteTimeout: cfg.Security.SessionAbsoluteTimeout,
		ReauthWindow: cfg.Security.ReauthWindow, Logger: env.log,
		Outbound: env.outbound, IM: newIMClients(env),
		TrustedProxies:  parsePrefixes(cfg.Server.TrustedProxies),
		SessionCacheTTL: 5 * time.Second, // 会话校验进程内短缓存（ADR-251）；auth_revoked 事件即时失效
	}
}

// registryOptions 是能力注册表的装配选项；生产对记录读取能力跳过运行时输出校验（ADR-251，性能）。
func registryOptions(cfg *config.Config, apiGroup string) registry.Options {
	return registry.Options{PublicURL: strings.TrimRight(cfg.Server.PublicURL, "/"), APIGroup: apiGroup, SkipRecordReadOutputCheck: true}
}
