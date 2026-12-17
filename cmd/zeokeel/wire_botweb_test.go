package main

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/botweb"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 网页嵌入与服务号入口的接线（第 23.6.3.2 节，ADR-409～411）：错误、渠道信息与回答在 platform 与 botweb 之间转换。
func TestBotWebErrMapping(t *testing.T) {
	cases := []struct {
		in   error
		want error
	}{
		{contract.Errorf(contract.CodeNotFound, "x"), botweb.ErrNotFound},
		{contract.Errorf(contract.CodeUnavailable, "停用"), botweb.ErrUnavailable},
		{platform.ErrBotDuplicateMessage, botweb.ErrDuplicate},
	}
	for _, c := range cases {
		if got := botWebErr(c.in); !errors.Is(got, c.want) {
			t.Fatalf("%v 应转换为 %v，得到 %v", c.in, c.want, got)
		}
	}
	if botWebErr(nil) != nil {
		t.Fatal("nil 应保持 nil")
	}
	other := errors.New("模型不可用")
	if got := botWebErr(other); !errors.Is(got, other) {
		t.Fatalf("其他错误原样返回：%v", got)
	}
}

func TestBotWebTargets(t *testing.T) {
	ch, bot := uuid.New(), uuid.New()
	w := botWebTarget(platform.BotWebTarget{ChannelID: ch, BotID: bot, Name: "小助手", Avatar: "🤖", Intro: "i", Greeting: "g", Audience: "internal",
		BotEnabled: true, ChannelEnabled: false})
	if w.ChannelID != ch || w.BotID != bot || w.Name != "小助手" || w.Avatar != "🤖" || w.Intro != "i" || w.Greeting != "g" || !w.Internal || !w.BotEnabled || w.ChannelEnabled {
		t.Fatalf("网页渠道转换不对：%+v", w)
	}
	if botWebTarget(platform.BotWebTarget{Audience: "external"}).Internal {
		t.Fatal("面向外部的机器人不是内部")
	}
	m := botMPTarget(platform.BotMPTarget{ChannelID: ch, BotID: bot, Name: "n", Greeting: "g", Audience: "external", Token: "t", AESKey: "k", AppID: "wx", AppSecret: "s",
		BotEnabled: true, ChannelEnabled: true})
	if m.ChannelID != ch || m.BotID != bot || m.Token != "t" || m.AESKey != "k" || m.AppID != "wx" || m.AppSecret != "s" || m.Internal || !m.BotEnabled || !m.ChannelEnabled || m.Greeting != "g" {
		t.Fatalf("服务号渠道转换不对：%+v", m)
	}
}

type recWebSink struct {
	delta, final string
	cites        []botweb.Citation
	id           uuid.UUID
}

func (r *recWebSink) Delta(t string) { r.delta += t }
func (r *recWebSink) Done(f string, c []botweb.Citation, id uuid.UUID) {
	r.final, r.cites, r.id = f, c, id
}

func TestBotWebSinkCarriesMessageID(t *testing.T) {
	rec := &recWebSink{}
	s := &botWebSink{s: rec}
	var _ platform.BotAnswerIDSink = s
	id := uuid.New()
	s.Delta("a")
	s.Answered(id)
	s.Done("答", []platform.BotCitation{{KBName: "库", Title: "页", Path: "p", Link: "/kb"}})
	if rec.delta != "a" || rec.final != "答" || rec.id != id || len(rec.cites) != 1 || rec.cites[0] != (botweb.Citation{KBName: "库", Title: "页", Link: "/kb"}) {
		t.Fatalf("回答转换不对：%+v", rec)
	}
}

func TestBotWebHandlerWiring(t *testing.T) {
	if (&wiring{}).botWebHandler(t.Context(), &serveEnv{cfg: &config.Config{}}) != nil {
		t.Fatal("平台未就绪时不挂载入口")
	}
	w := &wiring{platform: &platform.Service{}}
	if w.botWebHandler(t.Context(), &serveEnv{cfg: &config.Config{}}) == nil {
		t.Fatal("平台就绪时应挂载入口")
	}
}
