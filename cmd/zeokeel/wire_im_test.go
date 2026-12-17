package main

import (
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// ADR-085：配置了出站客户端时组织同步来源包含飞书；ADR-084：工作通知链接的站点地址去掉末尾斜杠。
func TestIMWiring(t *testing.T) {
	ob, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.PublicURL = "https://paas.example.com/"
	env := &serveEnv{outbound: ob, cfg: cfg}
	var ps []string
	for _, s := range orgSources(env) {
		ps = append(ps, s.Provider())
	}
	if !slices.Contains(ps, platform.SyncProviderFeishu) {
		t.Fatalf("提供方 %v", ps)
	}
	if newIMClients(&serveEnv{}) != nil || newIMClients(env) == nil {
		t.Fatal("没有出站客户端时不创建 IM 客户端")
	}
	if imPublicURL(env) != "https://paas.example.com" {
		t.Fatal(imPublicURL(env))
	}
}
