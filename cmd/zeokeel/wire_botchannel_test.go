package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/botchannel"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// 渠道层接线（第 23.6.3.1 节，ADR-397）：凭据按渠道取企业应用、问答与引用互相转换、只在 worker 角色启动连接。
func TestBotChannelCredentialMapping(t *testing.T) {
	cases := []struct {
		kind string
		sec  *platform.EnterpriseAppSecret
		want botchannel.Credentials
		err  bool
	}{
		{botchannel.KindWeCom, &platform.EnterpriseAppSecret{AppID: "ww1", Secret: "app", BotID: "aibot", BotSecret: "bs"}, botchannel.Credentials{AppID: "aibot", AppSecret: "bs"}, false},
		{botchannel.KindWeCom, &platform.EnterpriseAppSecret{AppID: "ww1", Secret: "app"}, botchannel.Credentials{}, true},
		{botchannel.KindFeishu, &platform.EnterpriseAppSecret{AppID: "cli", Secret: "s", Domain: "lark"}, botchannel.Credentials{AppID: "cli", AppSecret: "s", Domain: "lark"}, false},
		{botchannel.KindDingTalk, &platform.EnterpriseAppSecret{AppID: "ding", Secret: "s"}, botchannel.Credentials{AppID: "ding", AppSecret: "s"}, false},
		{botchannel.KindDingTalk, nil, botchannel.Credentials{}, true},
	}
	for _, c := range cases {
		got, err := botChannelCredentials(c.kind, c.sec)
		if c.err {
			if !errors.Is(err, botchannel.ErrNoCredentials) {
				t.Fatalf("%s: 应返回 ErrNoCredentials，得到 %v", c.kind, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("%s: %+v %v", c.kind, got, err)
		}
	}
	if botChannelAppItem(botchannel.KindWeCom) != platform.EnterpriseAppWeComBot || botChannelAppItem(botchannel.KindFeishu) != platform.EnterpriseAppFeishu {
		t.Fatal("渠道对应的企业应用不对")
	}
}

func TestBotChannelConfigAndSink(t *testing.T) {
	id, bot, app := uuid.New(), uuid.New(), uuid.New()
	at := time.Unix(10, 0)
	ch := botChannelFromConfig(platform.BotChannelConfig{ID: id, BotID: bot, BotName: "小助手", Kind: "feishu", EnterpriseAppID: &app,
		Config: map[string]string{"a": "b"}, Secrets: map[string]string{}, UpdatedAt: at})
	if ch.ID != id || ch.BotID != bot || ch.BotName != "小助手" || ch.Kind != "feishu" || ch.EnterpriseAppID == nil || *ch.EnterpriseAppID != app || ch.Config["a"] != "b" || !ch.UpdatedAt.Equal(at) {
		t.Fatalf("渠道配置转换不对: %+v", ch)
	}
	rec := &recSink{}
	s := botSinkAdapter{rec}
	s.Delta("x")
	s.Done("答", []platform.BotCitation{{KBName: "库", Title: "页", Path: "a.md", Link: "/kb/1"}})
	if rec.delta != "x" || rec.final != "答" || len(rec.cites) != 1 || rec.cites[0] != (botchannel.Citation{KBName: "库", Title: "页", Path: "a.md", Link: "/kb/1"}) {
		t.Fatalf("回答转换不对: %+v", rec)
	}
	if !errors.Is(botAnswerErr(platform.ErrBotDuplicateMessage), botchannel.ErrDuplicate) || botAnswerErr(nil) != nil {
		t.Fatal("重复消息应转换为 botchannel.ErrDuplicate")
	}
}

type recSink struct {
	delta, final string
	cites        []botchannel.Citation
}

func (r *recSink) Delta(t string)                         { r.delta += t }
func (r *recSink) Done(f string, c []botchannel.Citation) { r.final, r.cites = f, c }

func TestSetupBotChannels(t *testing.T) {
	ob, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	spawned := []string{}
	env := &serveEnv{cfg: &config.Config{Server: config.Server{Roles: []string{config.RoleAPI}}}, outbound: ob,
		spawn: func(name string, _ func(context.Context) error) { spawned = append(spawned, name) }}
	setupBotChannels(nil, env)
	setupBotChannels(&wiring{env: env}, env) // 平台未就绪
	w := &wiring{env: env, platform: &platform.Service{}}
	if specs := w.botChannelSpecs(); specs != nil {
		t.Fatal("平台库未就绪时不提供渠道能力")
	}
	setupBotChannels(w, env)
	if len(spawned) != 0 {
		t.Fatalf("没有 worker 角色时不应启动: %v", spawned)
	}
	env.cfg.Server.Roles = []string{config.RoleWorker}
	setupBotChannels(w, env)
	if len(spawned) != 1 || spawned[0] != "bot-channels" {
		t.Fatalf("worker 角色应启动渠道连接: %v", spawned)
	}
}

// 渠道连接状态与测试连接两个能力通过注册表校验（Schema、策略）。
func TestBotChannelSpecsBuild(t *testing.T) {
	m := botchannel.New(botchannel.Deps{}, botchannel.Options{})
	for _, sp := range botchannel.Specs(m, nil) {
		c, err := registry.Build(sp)
		if err != nil {
			t.Fatalf("%s: %v", sp.ID, err)
		}
		if c.Spec().Expose.MCP {
			t.Fatalf("%s 不应暴露给 MCP", sp.ID)
		}
	}
}
