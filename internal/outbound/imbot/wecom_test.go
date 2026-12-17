package imbot_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot/imbottest"
)

func newOutbound(t *testing.T) *outbound.Client {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	require.NoError(t, err)
	return c
}

// collector 收集入站消息与对应的 Replier。
type collector struct {
	mu   sync.Mutex
	msgs []imbot.Message
	reps []imbot.Replier
}

func (c *collector) handle(m imbot.Message, r imbot.Replier) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, m)
	c.reps = append(c.reps, r)
}

func (c *collector) wait(t *testing.T, n int) ([]imbot.Message, []imbot.Replier) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c.mu.Lock()
		if len(c.msgs) >= n {
			m, r := append([]imbot.Message(nil), c.msgs...), append([]imbot.Replier(nil), c.reps...)
			c.mu.Unlock()
			return m, r
		}
		c.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("等待 %d 条消息超时", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// runBot 在后台运行 bot，返回 ready 通道与结果通道。
func runBot(ctx context.Context, b imbot.Bot, h imbot.Handler) (<-chan struct{}, <-chan error) {
	ready := make(chan struct{}, 4)
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx, func() { ready <- struct{}{} }, h) }()
	return ready, done
}

func waitReady(t *testing.T, ready <-chan struct{}, done <-chan error) {
	t.Helper()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("连接未就绪即结束: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("等待连接就绪超时")
	}
}

func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Run 返回超时")
		return nil
	}
}

func newWeCom(t *testing.T, m *imbottest.WeCom, secret string) *imbot.WeCom {
	return &imbot.WeCom{WS: newOutbound(t), URL: m.URL(), BotID: "bot1", Secret: secret, Heartbeat: time.Hour}
}

func TestWeCom_SubscribeReadyAndCancel(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s3cret")
	defer m.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := runBot(ctx, newWeCom(t, m, "s3cret"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	f := m.Frames()[0]
	assert.Equal(t, "aibot_subscribe", f["cmd"])
	assert.True(t, strings.HasPrefix(f["headers"].(map[string]any)["req_id"].(string), "aibot_subscribe_"))
	body := f["body"].(map[string]any)
	assert.Equal(t, "bot1", body["bot_id"])
	assert.Equal(t, "s3cret", body["secret"])
	cancel()
	assert.NoError(t, waitDone(t, done), "ctx 取消时 Run 返回 nil")
}

func TestWeCom_AuthFailure(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s3cret")
	defer m.Close()
	_, done := runBot(context.Background(), newWeCom(t, m, "wrong"), func(imbot.Message, imbot.Replier) {})
	err := waitDone(t, done)
	require.Error(t, err)
	assert.True(t, errors.Is(err, imbot.ErrAuth), "认证失败应为 ErrAuth：%v", err)
}

func TestWeCom_HeartbeatSentAndMissedAckDisconnects(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	b := newWeCom(t, m, "s")
	b.Heartbeat = 30 * time.Millisecond
	ready, done := runBot(context.Background(), b, func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	require.Eventually(t, func() bool { return m.Pings() >= 3 }, 2*time.Second, 5*time.Millisecond)
	for _, f := range m.Frames() {
		if f["cmd"] == "ping" {
			assert.True(t, strings.HasPrefix(f["headers"].(map[string]any)["req_id"].(string), "ping_"))
		}
	}
	m.SetIgnorePing(true)
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrStale), "连续 2 次心跳没有回执应断开：%v", err)
}

func TestWeCom_ReceiveSingleGroupAndOtherKinds(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newWeCom(t, m, "s"), c.handle)
	waitReady(t, ready, done)
	m.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "zhangsan", Text: "年假怎么请？"})
	m.Push(imbottest.WeComMsg{MsgID: "m2", ChatType: "group", ChatID: "wrkG1", UserID: "lisi", Text: "@小助手 报销流程"})
	m.Push(imbottest.WeComMsg{MsgID: "m3", ChatType: "single", UserID: "zhangsan", MsgType: "mixed", Text: "看看这张图"})
	m.Push(imbottest.WeComMsg{MsgID: "m4", ChatType: "single", UserID: "zhangsan", MsgType: "voice", Text: "语音转文字"})
	m.Push(imbottest.WeComMsg{MsgID: "m5", ChatType: "single", UserID: "zhangsan", MsgType: "image"})
	msgs, _ := c.wait(t, 5)
	assert.Equal(t, imbot.Message{ID: "m1", ChatID: "zhangsan", SenderID: "zhangsan", Text: "年假怎么请？", Kind: "text"}, msgs[0])
	assert.Equal(t, imbot.Message{ID: "m2", ChatID: "wrkG1", SenderID: "lisi", IsGroup: true, Mentioned: true, Text: "报销流程", Kind: "text"}, msgs[1])
	assert.Equal(t, "看看这张图", msgs[2].Text)
	assert.Equal(t, "语音转文字", msgs[3].Text)
	assert.Equal(t, "", msgs[4].Text)
	assert.Equal(t, "image", msgs[4].Kind)
}

func TestWeCom_SendAndStreamReplies(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newWeCom(t, m, "s"), c.handle)
	waitReady(t, ready, done)
	req1 := m.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "u", Text: "q1"})
	req2 := m.Push(imbottest.WeComMsg{MsgID: "m2", ChatType: "single", UserID: "u", Text: "q2"})
	_, reps := c.wait(t, 2)
	ctx := context.Background()
	assert.Equal(t, 20480, reps[0].MaxBytes())

	require.NoError(t, reps[0].Send(ctx, "一次性回答"))
	st, ok := reps[1].(imbot.Streamer)
	require.True(t, ok, "企业微信支持流式")
	s, err := st.OpenStream(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Update(ctx, "正在查找…"))
	require.NoError(t, s.Update(ctx, "答案前半"))
	require.NoError(t, s.Finish(ctx, "答案前半，后半"))

	rs := m.Replies()
	require.Len(t, rs, 4)
	assert.Equal(t, req1, rs[0].ReqID)
	assert.True(t, rs[0].Finish)
	assert.Equal(t, "一次性回答", rs[0].Content)
	for _, r := range rs[1:] {
		assert.Equal(t, req2, r.ReqID, "同一回调的回复沿用回调的 req_id")
		assert.Equal(t, rs[1].StreamID, r.StreamID, "同一个流沿用 stream.id")
	}
	assert.NotEqual(t, rs[0].StreamID, rs[1].StreamID)
	assert.False(t, rs[1].Finish)
	assert.False(t, rs[2].Finish)
	assert.True(t, rs[3].Finish)
	assert.Equal(t, "答案前半，后半", rs[3].Content)
}

func TestWeCom_ReplyErrorCode(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newWeCom(t, m, "s"), c.handle)
	waitReady(t, ready, done)
	m.SetReplyErr(40008)
	m.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "u", Text: "q"})
	_, reps := c.wait(t, 1)
	err := reps[0].Send(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "40008")
}

func TestWeCom_KickedAndDropped(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	ready, done := runBot(context.Background(), newWeCom(t, m, "s"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	m.Kick()
	err := waitDone(t, done)
	assert.True(t, errors.Is(err, imbot.ErrKicked), "被踢下线：%v", err)

	ready, done = runBot(context.Background(), newWeCom(t, m, "s"), func(imbot.Message, imbot.Replier) {})
	waitReady(t, ready, done)
	m.Drop()
	err = waitDone(t, done)
	require.Error(t, err)
	assert.False(t, errors.Is(err, imbot.ErrAuth))
}

func TestWeCom_ReplyAfterDisconnectFailsFast(t *testing.T) {
	m := imbottest.NewWeCom("bot1", "s")
	defer m.Close()
	var c collector
	ready, done := runBot(context.Background(), newWeCom(t, m, "s"), c.handle)
	waitReady(t, ready, done)
	m.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "u", Text: "q"})
	_, reps := c.wait(t, 1)
	m.Drop()
	_ = waitDone(t, done)
	start := time.Now()
	require.Error(t, reps[0].Send(context.Background(), "迟到的回答"))
	assert.Less(t, time.Since(start), time.Second)
}

func TestStripLeadingMentions(t *testing.T) {
	assert.Equal(t, "报销流程", imbot.StripLeadingMentions("@小助手 报销流程"))
	assert.Equal(t, "报销流程", imbot.StripLeadingMentions(" @小助手  @张三 报销流程"))
	assert.Equal(t, "", imbot.StripLeadingMentions("@小助手"))
	assert.Equal(t, "邮箱 a@b.com 怎么用", imbot.StripLeadingMentions("邮箱 a@b.com 怎么用"))
}
