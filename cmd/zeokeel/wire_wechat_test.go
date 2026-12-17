package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 微信 ClawBot（ADR-303）：有出站客户端才注入协议客户端；worker 只在助理启用、含 worker 角色且平台就绪时启动。
func TestWechatWiring(t *testing.T) {
	if wechatAPI(nil) != nil {
		t.Fatal("没有出站客户端时不应注入微信协议客户端")
	}
	ob, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if wechatAPI(&serveEnv{outbound: ob}) == nil {
		t.Fatal("有出站客户端时应注入微信协议客户端")
	}
	log := slog.New(slog.DiscardHandler)
	spawned := 0
	env := &serveEnv{cfg: &config.Config{Server: config.Server{Roles: []string{config.RoleWorker}}}, log: log,
		spawn: func(string, func(context.Context) error) { spawned++ }}
	setupWechat(nil, env)
	setupWechat(&wiring{}, env) // 平台未就绪
	env.cfg.Assistant.Enabled = false
	setupWechat(&wiring{platform: &platform.Service{}}, env)
	env.cfg.Assistant.Enabled = true
	env.cfg.Server.Roles = []string{config.RoleAPI}
	setupWechat(&wiring{platform: &platform.Service{}}, env)
	if spawned != 0 {
		t.Fatalf("不满足条件时不应启动: %d", spawned)
	}
	env.cfg.Server.Roles = []string{config.RoleWorker}
	setupWechat(&wiring{platform: &platform.Service{}}, env)
	if spawned != 1 {
		t.Fatalf("应启动微信 worker: %d", spawned)
	}
}
