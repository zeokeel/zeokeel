package imbot_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot/imbottest"
)

func newDingTalk(t *testing.T, m *imbottest.DingTalk, secret string) *imbot.DingTalk {
	t.Helper()
	oc := newOutbound(t)
	return &imbot.DingTalk{WS: oc, HTTP: oc, APIBaseURL: m.URL(), ClientID: "ding1", ClientSecret: secret, Version: "t"}
}

func TestDingTalk_OpenSubscribeReadyCancel(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := runBot(ctx, newDingTalk(t, m, "sec"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	subs, ua := m.Subscriptions()
	assert.Contains(t, subs, map[string]string{"type": "CALLBACK", "topic": "/v1.0/im/bot/messages/get"})
	assert.Contains(t, subs, map[string]string{"type": "SYSTEM", "topic": "ping"})
	assert.Contains(t, subs, map[string]string{"type": "SYSTEM", "topic": "disconnect"})
	assert.Contains(t, ua, "zeokeel")
	cancel()
	assert.NoError(t, waitDone(t, done))
}

func TestDingTalk_AuthFailure(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	_, done := runBot(context.Background(), newDingTalk(t, m, "bad"), func(imbot.Message, imbot.Replier) {})
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrAuth), "%v", err)
	assert.Equal(t, 0, m.Connections())
}

func TestDingTalk_SystemPingEchoAndDisconnect(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	ready, done := runBot(context.Background(), newDingTalk(t, m, "sec"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	id := m.Ping("abc")
	require.Eventually(t, func() bool { _, ok := m.AckOf(id); return ok }, time.Second, 5*time.Millisecond)
	a, _ := m.AckOf(id)
	assert.Equal(t, 200, a.Code)
	assert.JSONEq(t, `{"opaque":"abc"}`, a.Data, "ping 的 data 原样带回")
	m.Disconnect()
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrClosed), "%v", err)
}

func TestDingTalk_StaleWithoutData(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	b := newDingTalk(t, m, "sec")
	b.KeepAlive = 20 * time.Millisecond
	b.Grace = 20 * time.Millisecond
	ready, done := runBot(context.Background(), b, func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	// 服务端会自动回 WebSocket pong，所以连接正常时不应判定断线
	select {
	case err := <-done:
		t.Fatalf("有 pong 时不应断开: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	m.SetSilent(true)
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrStale), "%v", err)
}

func TestDingTalk_ReceiveAckAndKinds(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newDingTalk(t, m, "sec"), c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	id1 := m.Push(imbottest.DingTalkMsg{MsgID: "m1", ConversationID: "cid1", SenderStaffID: "staff1", SenderID: "$enc1", Text: "  年假怎么请  "})
	m.Push(imbottest.DingTalkMsg{MsgID: "m2", ConversationID: "cidG", Group: true, InAtList: true, SenderID: "$enc2", Text: "报销"})
	m.Push(imbottest.DingTalkMsg{MsgID: "m3", ConversationID: "cidG", Group: true, InAtList: false, SenderID: "$enc2", Text: "闲聊"})
	m.Push(imbottest.DingTalkMsg{MsgID: "m4", ConversationID: "cid1", SenderStaffID: "staff1", MsgType: "richText", Text: "富文本问题"})
	m.Push(imbottest.DingTalkMsg{MsgID: "m5", ConversationID: "cid1", SenderStaffID: "staff1", MsgType: "audio", Text: "语音识别"})
	m.Push(imbottest.DingTalkMsg{MsgID: "m6", ConversationID: "cid1", SenderStaffID: "staff1", MsgType: "picture"})
	msgs, _ := c.wait(t, 6)
	assert.Equal(t, imbot.Message{ID: "m1", ChatID: "staff1", SenderID: "staff1", Text: "年假怎么请", Kind: "text"}, msgs[0])
	assert.Equal(t, imbot.Message{ID: "m2", ChatID: "cidG", SenderID: "$enc2", IsGroup: true, Mentioned: true, Text: "报销", Kind: "text"}, msgs[1])
	assert.False(t, msgs[2].Mentioned)
	assert.Equal(t, "富文本问题", msgs[3].Text)
	assert.Equal(t, "语音识别", msgs[4].Text)
	assert.Equal(t, "", msgs[5].Text)
	a, ok := m.AckOf(id1)
	require.True(t, ok, "收到机器人消息要应答")
	assert.Equal(t, 200, a.Code)
}

func TestDingTalk_ReplyMarkdownAndErrors(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newDingTalk(t, m, "sec"), c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	m.Push(imbottest.DingTalkMsg{MsgID: "m1", ConversationID: "cid1", SenderStaffID: "s", Text: "q"})
	m.Push(imbottest.DingTalkMsg{MsgID: "m2", ConversationID: "cid1", SenderStaffID: "s", Text: "q", WebhookExpired: true})
	_, reps := c.wait(t, 2)
	_, streams := reps[0].(imbot.Streamer)
	assert.False(t, streams, "钉钉第一版不流式")
	assert.Equal(t, imbot.DingTalkMaxBytes, reps[0].MaxBytes())
	require.NoError(t, reps[0].Send(context.Background(), "## 年假规定\n\n每年 5 天"))
	rs := m.Replies()
	require.Len(t, rs, 1)
	assert.Equal(t, "m1", rs[0].Session)
	assert.Equal(t, "markdown", rs[0].MsgType)
	assert.Equal(t, "年假规定", rs[0].Title)
	assert.Equal(t, "## 年假规定\n\n每年 5 天", rs[0].Text)

	err := reps[1].Send(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "过期")

	m.SetReplyCode(300001)
	err = reps[0].Send(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "300001")
}

func TestDingTalk_DropReturnsError(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	ready, done := runBot(context.Background(), newDingTalk(t, m, "sec"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	m.Drop()
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrClosed), "%v", err)
}

func TestDingTalkTitle(t *testing.T) {
	assert.Equal(t, "年假规定", imbot.DingTalkTitle("## 年假规定\n内容"))
	assert.Equal(t, "这是一段很长很长很长很长很长很长的回答第", imbot.DingTalkTitle("这是一段很长很长很长很长很长很长的回答第一行文字"))
	assert.Equal(t, "回复", imbot.DingTalkTitle("\n\n  "))
	assert.Equal(t, "链接", imbot.DingTalkTitle("**[链接](http://x)**"))
}
