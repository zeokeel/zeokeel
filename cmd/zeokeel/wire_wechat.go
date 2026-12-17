package main

import (
	"log/slog"
	"slices"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 微信 ClawBot 渠道接线（第 21.12.5 节，ADR-303、305）：
//   - wechatAPI：协议客户端 internal/outbound/ilink（经平台唯一的出站客户端），注入 platform.Deps.Wechat；
//   - setupWechat：助理启用且实例含 worker 角色时启动 WechatWorker（租约认领，多实例安全）。

func wechatAPI(env *serveEnv) platform.WechatAPI {
	if env == nil || env.outbound == nil {
		return nil
	}
	return ilink.New(env.outbound, readBuildInfo().Version)
}

func setupWechat(w *wiring, env *serveEnv) {
	if w == nil || env == nil || env.cfg == nil || w.platform == nil || env.spawn == nil {
		return
	}
	log := env.log
	if log == nil {
		log = slog.Default()
	}
	if !env.cfg.Assistant.Enabled || !slices.Contains(env.cfg.Server.Roles, config.RoleWorker) {
		return
	}
	env.spawn("wechat-worker", platform.NewWechatWorker(w.platform, w.instanceID.String()).Run)
	log.Info("微信 ClawBot 渠道 worker 已启动（管理员在 AI 助理就绪页开启后生效）")
}
