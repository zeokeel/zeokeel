package main

import (
	"net/netip"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 认证服务按 server.trusted_proxies 识别客户端 IP（登录限流、会话 ip，第 15.1.2 节，ADR-089）：
// 原装配没有传入，经反向代理部署时所有请求都按代理地址计数。
func TestAuthOptionsTrustedProxies(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.PublicURL = "https://paas.example.com/"
	cfg.Server.TrustedProxies = []string{"10.0.0.0/8", "192.168.1.1"}
	cfg.Security.ReauthWindow = 5 * time.Minute
	w := &wiring{pools: &store.Pools{}}
	o := w.authOptions(&serveEnv{cfg: cfg})
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.1/32")}
	if len(o.TrustedProxies) != 2 || o.TrustedProxies[0] != want[0] || o.TrustedProxies[1] != want[1] {
		t.Fatalf("TrustedProxies = %v", o.TrustedProxies)
	}
	if o.SessionCacheTTL != 5*time.Second {
		t.Fatalf("浏览器会话校验应有 5 秒进程内缓存（ADR-251）：%v", o.SessionCacheTTL)
	}
	if o.PublicURL != "https://paas.example.com" || o.ReauthWindow != 5*time.Minute {
		t.Fatalf("其他选项: %+v", o)
	}
}

// 生产注册表对记录读取能力跳过运行时输出校验（ADR-251）。
func TestRegistryOptionsSkipRecordReadOutputCheck(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.PublicURL = "https://paas.example.com/"
	o := registryOptions(cfg, "paas.example.com")
	if !o.SkipRecordReadOutputCheck || o.PublicURL != "https://paas.example.com" || o.APIGroup != "paas.example.com" {
		t.Fatalf("registry.Options = %+v", o)
	}
}
