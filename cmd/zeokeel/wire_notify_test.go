package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeChannelConfigs struct {
	chs []platform.NotifyChannelConfig
	err error
}

func (f fakeChannelConfigs) NotifyChannels(context.Context) ([]platform.NotifyChannelConfig, error) {
	return f.chs, f.err
}

// 通知渠道：platform 设置 notify.channels → workflow.ChannelSource。
func TestNotifyChannelSource(t *testing.T) {
	src := notifyChannelSource{fakeChannelConfigs{chs: []platform.NotifyChannelConfig{
		{Name: "a", Type: "dingtalk", URL: "https://x.example.com", Secret: "s", Kinds: []string{"approval"}}}}}
	got, err := src.NotifyChannels(t.Context())
	if err != nil || len(got) != 1 || got[0].Name != "a" || got[0].Type != "dingtalk" || got[0].URL != "https://x.example.com" ||
		got[0].Secret != "s" || got[0].Kinds[0] != "approval" {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := (notifyChannelSource{fakeChannelConfigs{err: errors.New("x")}}).NotifyChannels(t.Context()); err == nil {
		t.Fatal("应返回错误")
	}
}

type fakeWFPusher struct {
	n   workflow.Notification
	key string
}

func (f *fakeWFPusher) PushToChannels(_ context.Context, _ pgx.Tx, n workflow.Notification, key string) error {
	f.n, f.key = n, key
	return nil
}

// platform.notification.send → workflow.PushToChannels（流程引擎在 platform 之后创建，调用时取得）。
func TestLateChannelPusher(t *testing.T) {
	var eng channelPushEngine
	p := lateChannelPusher{func() channelPushEngine { return eng }}
	if err := p.PushToChannels(t.Context(), nil, platform.SentNotification{ID: "1"}); err != nil {
		t.Fatal("引擎未就绪时跳过", err)
	}
	f := &fakeWFPusher{}
	eng = f
	if err := p.PushToChannels(t.Context(), nil, platform.SentNotification{ID: "k", App: "crm", Kind: "automation", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if f.key != "k" || f.n.App != "crm" || f.n.Kind != "automation" || f.n.Title != "t" || f.n.Body != "b" {
		t.Fatalf("%+v %s", f.n, f.key)
	}
}

// 平台个人通知（助理在等你，ADR-244）→ workflow notify.deliver（InAppWritten：只推 IM / 邮件）。
func TestPersonalPusher(t *testing.T) {
	var got workflow.Notification
	var key string
	p := personalPusher{enqueue: func(_ context.Context, _ store.DBTX, n workflow.Notification, k string) error {
		got, key = n, k
		return nil
	}}
	u := uuid.New()
	if err := p.PushPersonal(t.Context(), nil, platform.PersonalNotification{Key: "agent_notify:1", User: u, Kind: "agent_waiting",
		Title: "助理需要你确认", Body: "新建客户", Link: []byte(`{"page":"assistant"}`)}); err != nil {
		t.Fatal(err)
	}
	if key != "agent_notify:1" || !got.InAppWritten || len(got.Users) != 1 || got.Users[0] != u || got.Kind != "agent_waiting" ||
		got.Title != "助理需要你确认" || got.Body != "新建客户" || string(got.Link) != `{"page":"assistant"}` || got.App != "" {
		t.Fatalf("%+v %s", got, key)
	}
}
