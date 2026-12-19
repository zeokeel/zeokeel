package imbot_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot/imbottest"
)

func newFeishu(t *testing.T, m *imbottest.Feishu, secret string) *imbot.Feishu {
	t.Helper()
	oc := newOutbound(t)
	api := imapi.New(oc)
	api.Feishu.BaseURL = m.URL()
	return &imbot.Feishu{WS: oc, HTTP: oc, Tokens: api.Feishu, BaseURL: m.URL(), AppID: "cli_1", AppSecret: secret}
}

func TestFeishu_ConnectReadyCancel(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := runBot(ctx, newFeishu(t, m, "sec"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	assert.True(t, m.WaitConnected(time.Second))
	cancel()
	assert.NoError(t, waitDone(t, done))
}

func TestFeishu_AuthFailure(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	_, done := runBot(context.Background(), newFeishu(t, m, "bad"), func(imbot.Message, imbot.Replier) {})
	err := waitDone(t, done)
	require.Error(t, err)
	assert.True(t, errors.Is(err, imbot.ErrAuth), "%v", err)
	assert.Contains(t, err.Error(), "10003")
	assert.Equal(t, 0, m.Connections(), "取不到连接地址时不建立 WebSocket")
}

func TestFeishu_PingPongAndStale(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	b := newFeishu(t, m, "sec")
	b.PingInterval = 30 * time.Millisecond
	b.Grace = 20 * time.Millisecond
	ready, done := runBot(context.Background(), b, func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.Eventually(t, func() bool { return m.Pings() >= 3 }, 2*time.Second, 5*time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("有 pong 时不应断开: %v", err)
	default:
	}
	m.SetIgnorePing(true)
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrStale), "%v", err)
}

func TestFeishu_ReceiveAckAndMentions(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newFeishu(t, m, "sec"), c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	require.True(t, m.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_u1", Text: "年假怎么请"}))
	require.True(t, m.PushText(imbottest.FeishuText{MessageID: "om_2", ChatID: "oc_g", ChatType: "group", SenderOpenID: "ou_u2",
		Text: "@_user_1 问下 @_user_2 的假期", Mentions: []imbottest.FeishuMention{{Key: "@_user_1", OpenID: "ou_bot", Name: "小助手"}, {Key: "@_user_2", OpenID: "ou_z", Name: "张三"}}}))
	require.True(t, m.PushText(imbottest.FeishuText{MessageID: "om_3", ChatID: "oc_g", ChatType: "group", SenderOpenID: "ou_u2",
		Text: "@_user_1 你好", Mentions: []imbottest.FeishuMention{{Key: "@_user_1", OpenID: "ou_z", Name: "张三"}}}))
	// 拆成 3 个包的事件要拼起来
	require.True(t, m.PushEvent("om_4", imbottest.TextEvent(imbottest.FeishuText{MessageID: "om_4", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_u1", Text: strings.Repeat("长", 50)}), 3))
	require.True(t, m.PushText(imbottest.FeishuText{MessageID: "om_5", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_u1", MessageType: "image"}))

	msgs, _ := c.wait(t, 5)
	assert.Equal(t, imbot.Message{ID: "om_1", ChatID: "ou_u1", SenderID: "ou_u1", Text: "年假怎么请", Kind: "text"}, msgs[0])
	assert.Equal(t, imbot.Message{ID: "om_2", ChatID: "oc_g", SenderID: "ou_u2", IsGroup: true, Mentioned: true, Text: "问下 @张三 的假期", Kind: "text"}, msgs[1])
	assert.True(t, msgs[2].IsGroup)
	assert.False(t, msgs[2].Mentioned, "@ 的是别人不是机器人")
	assert.Equal(t, strings.Repeat("长", 50), msgs[3].Text)
	assert.Equal(t, "", msgs[4].Text)
	assert.Equal(t, "image", msgs[4].Kind)

	require.Eventually(t, func() bool { return len(m.Acks()) >= 5 }, time.Second, 5*time.Millisecond)
	for _, a := range m.Acks() {
		assert.JSONEq(t, `{"code":200,"headers":null,"data":null}`, a.Payload)
		assert.NotEmpty(t, a.BizRT)
	}
	assert.Equal(t, "om_4", m.Acks()[3].MessageID, "拆包的事件只应答一次（拼完后）")
}

func TestFeishu_Reply(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newFeishu(t, m, "sec"), c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	m.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_u1", Text: "q"})
	_, reps := c.wait(t, 1)
	_, streams := reps[0].(imbot.Streamer)
	assert.True(t, streams, "飞书支持流式卡片（ADR-477）；Send 仍是一次性回复")
	assert.Equal(t, imbot.FeishuMaxBytes, reps[0].MaxBytes())
	require.NoError(t, reps[0].Send(context.Background(), "**加粗** 和 <b>标签</b> & 符号\n- 列表"))
	rs := m.Replies()
	require.Len(t, rs, 1)
	assert.Equal(t, "om_1", rs[0].MessageID)
	assert.Equal(t, "interactive", rs[0].MsgType)
	assert.Equal(t, "**加粗** 和 <b>标签</b> & 符号\n- 列表", rs[0].Markdown)
	assert.Contains(t, rs[0].Content, `"schema":"2.0"`)

	m.SetReplyCode(230002)
	err := reps[0].Send(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "230002")
}

func TestFeishu_DropReturnsError(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	ready, done := runBot(context.Background(), newFeishu(t, m, "sec"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	m.Drop()
	err := waitDone(t, done)
	require.Error(t, err)
	assert.True(t, errors.Is(err, imbot.ErrClosed), "%v", err)
}
