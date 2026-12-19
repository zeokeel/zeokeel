package botchannel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot/imbottest"
)

type fakeSource struct {
	mu    sync.Mutex
	chans map[string][]Channel
	err   error
}

func (f *fakeSource) Channels(_ context.Context, kind string) ([]Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]Channel(nil), f.chans[kind]...), nil
}

func (f *fakeSource) set(chs ...Channel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chans = map[string][]Channel{}
	for _, c := range chs {
		f.chans[c.Kind] = append(f.chans[c.Kind], c)
	}
}

type fakeCreds struct {
	mu   sync.Mutex
	cred map[uuid.UUID]Credentials
}

func (f *fakeCreds) Credentials(_ context.Context, ch Channel) (Credentials, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.cred[ch.ID]
	if !ok {
		return Credentials{}, ErrNoCredentials
	}
	return c, nil
}

func (f *fakeCreds) put(id uuid.UUID, c Credentials) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cred == nil {
		f.cred = map[uuid.UUID]Credentials{}
	}
	f.cred[id] = c
}

type statusEvent struct {
	id      uuid.UUID
	status  string
	message string
}

type recordStatus struct {
	mu     sync.Mutex
	events []statusEvent
}

func (r *recordStatus) SetStatus(_ context.Context, id uuid.UUID, status, msg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, statusEvent{id, status, msg})
	return nil
}

func (r *recordStatus) last(id uuid.UUID) statusEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].id == id {
			return r.events[i]
		}
	}
	return statusEvent{}
}

func (r *recordStatus) count(id uuid.UUID, status string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e.id == id && e.status == status {
			n++
		}
	}
	return n
}

type fakeLeases struct {
	mu    sync.Mutex
	grant bool
	held  map[uuid.UUID]string
}

func (l *fakeLeases) Claim(_ context.Context, ids []uuid.UUID, owner string, _ time.Time) ([]uuid.UUID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.grant {
		return nil, nil
	}
	if l.held == nil {
		l.held = map[uuid.UUID]string{}
	}
	for _, id := range ids {
		l.held[id] = owner
	}
	return ids, nil
}

func (l *fakeLeases) Release(_ context.Context, ids []uuid.UUID, _ string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		delete(l.held, id)
	}
	return nil
}

type env struct {
	wecom  *imbottest.WeCom
	feishu *imbottest.Feishu
	ding   *imbottest.DingTalk
	src    *fakeSource
	creds  *fakeCreds
	status *recordStatus
	ans    *answererFunc
	mgr    *Manager
	cancel context.CancelFunc
	done   chan error
	leases *fakeLeases
}

func newEnv(t *testing.T, ans *answererFunc, o Options, leases *fakeLeases) *env {
	t.Helper()
	e := &env{
		wecom: imbottest.NewWeCom("bot1", "wsec"), feishu: imbottest.NewFeishu("cli_1", "fsec"), ding: imbottest.NewDingTalk("ding1", "dsec"),
		src: &fakeSource{}, creds: &fakeCreds{}, status: &recordStatus{}, ans: ans, leases: leases,
	}
	t.Cleanup(func() { e.wecom.Close(); e.feishu.Close(); e.ding.Close() })
	oc, err := outbound.New(outbound.Options{})
	require.NoError(t, err)
	api := imapi.New(oc)
	api.Feishu.BaseURL = e.feishu.URL()
	api.DingTalk.APIBaseURL = e.ding.URL()
	if o.SyncInterval == 0 {
		o.SyncInterval = 20 * time.Millisecond
	}
	if o.BackoffMin == 0 {
		o.BackoffMin = 10 * time.Millisecond
	}
	if o.BackoffMax == 0 {
		o.BackoffMax = 50 * time.Millisecond
	}
	if o.InstanceID == "" {
		o.InstanceID = "inst-1"
	}
	if o.StreamInterval == 0 {
		o.StreamInterval = time.Nanosecond
	}
	d := Deps{Channels: e.src, Creds: e.creds, Answerer: ans, Status: e.status,
		Factory: NewFactory(FactoryConfig{WS: oc, HTTP: oc, Tokens: api.Feishu, DingTokens: api.DingTalk, Version: "test",
			WeComURL: e.wecom.URL(), FeishuBaseURL: e.feishu.URL(), DingTalkBaseURL: e.ding.URL()})}
	if leases != nil {
		d.Leases = leases
	}
	e.mgr = New(d, o)
	return e
}

func (e *env) start() {
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.done = make(chan error, 1)
	go func() { e.done <- e.mgr.Run(ctx) }()
}

func (e *env) stop(t *testing.T) {
	t.Helper()
	e.cancel()
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
		t.Fatal("管理器没有在取消后退出")
	}
}

func (e *env) waitStatus(t *testing.T, id uuid.UUID, status string) statusEvent {
	t.Helper()
	require.Eventually(t, func() bool { return e.status.last(id).status == status }, 3*time.Second, 5*time.Millisecond,
		"等待状态 %s，最后为 %+v", status, e.status.last(id))
	return e.status.last(id)
}

func channel(kind string) Channel {
	return Channel{ID: uuid.New(), BotID: uuid.New(), BotName: "小助手", Kind: kind, Config: map[string]string{}, UpdatedAt: time.Unix(100, 0)}
}

func streamingAnswer() *answererFunc {
	return &answererFunc{fn: func(_ context.Context, q BotQuestion, sink BotReplySink) error {
		sink.Delta("关于「")
		sink.Delta(q.Text + "」")
		sink.Done("关于「"+q.Text+"」的回答", nil)
		return nil
	}}
}

func TestManager_WeComEndToEnd(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindWeCom)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "bot1", AppSecret: "wsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	assert.Equal(t, 1, e.status.count(ch.ID, StatusPending), "先报连接中")

	e.wecom.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "zhangsan", Text: "年假"})
	e.wecom.Push(imbottest.WeComMsg{MsgID: "m1", ChatType: "single", UserID: "zhangsan", Text: "年假"}) // 重推
	e.wecom.Push(imbottest.WeComMsg{MsgID: "m2", ChatType: "group", ChatID: "wrkG", UserID: "lisi", Text: "@小助手 报销"})
	require.True(t, e.wecom.WaitReplies(2, 3*time.Second))
	time.Sleep(50 * time.Millisecond)
	assert.ElementsMatch(t, []string{"关于「年假」的回答", "关于「报销」的回答"}, e.wecom.FinalContents())
	qs := e.ans.questions()
	require.Len(t, qs, 2, "重推的消息只回答一次")
	peers := []string{qs[0].PeerKey, qs[1].PeerKey}
	assert.ElementsMatch(t, []string{"user:zhangsan", "group:wrkG"}, peers)
	first := e.wecom.Replies()[0]
	assert.False(t, first.Finish)
	assert.Equal(t, streamPlaceholder, first.Content, "企业微信先显示正在查找")
}

func TestManager_ReconnectAfterDropAndKick(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindWeCom)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "bot1", AppSecret: "wsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	e.wecom.Drop()
	require.Eventually(t, func() bool { return e.wecom.Subscribed() >= 2 && e.wecom.Connected() }, 3*time.Second, 5*time.Millisecond, "断线后自动重连")
	e.waitStatus(t, ch.ID, StatusConnected)
	assert.GreaterOrEqual(t, e.status.count(ch.ID, StatusError), 1, "断线时报出错原因")

	e.wecom.Kick()
	require.Eventually(t, func() bool { return e.wecom.Subscribed() >= 3 && e.wecom.Connected() }, 3*time.Second, 5*time.Millisecond, "被踢后自动重连")
	e.wecom.Push(imbottest.WeComMsg{MsgID: "m9", ChatType: "single", UserID: "u", Text: "还在吗"})
	require.True(t, e.wecom.WaitReplies(1, 3*time.Second), "重连后照常回答")
}

func TestManager_AuthErrorThenFixed(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindWeCom)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "bot1", AppSecret: "wrong"})
	e.start()
	defer e.stop(t)
	ev := e.waitStatus(t, ch.ID, StatusError)
	assert.Contains(t, ev.message, "BotID 或 Secret 不对")
	e.creds.put(ch.ID, Credentials{AppID: "bot1", AppSecret: "wsec"})
	e.waitStatus(t, ch.ID, StatusConnected)
}

func TestManager_NoCredentials(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindFeishu)
	e.src.set(ch)
	e.start()
	defer e.stop(t)
	ev := e.waitStatus(t, ch.ID, StatusError)
	assert.Contains(t, ev.message, "还没有")
	assert.Contains(t, ev.message, "登录方式")
	assert.Equal(t, 0, e.feishu.Connections())
}

func TestManager_DisableStopsConnection(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindDingTalk)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.ding.WaitConnected(time.Second))
	e.src.set() // 停用
	require.Eventually(t, func() bool { return !e.ding.Connected() }, 3*time.Second, 5*time.Millisecond, "停用后断开连接")
}

func TestManager_SourceErrorKeepsRunning(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindDingTalk)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	e.src.mu.Lock()
	e.src.err = errors.New("数据库暂时不可用")
	e.src.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	assert.True(t, e.ding.Connected(), "读取渠道失败时不断开已有连接")
}

func TestManager_FeishuMentionFilterAndSplit(t *testing.T) {
	long := strings.Repeat("飞书的长回答。", 1500) // 约 31 KB
	ans := &answererFunc{fn: func(_ context.Context, q BotQuestion, sink BotReplySink) error {
		if q.Text == "长" {
			sink.Done(long, nil)
		} else {
			sink.Done("好的："+q.Text, nil)
		}
		return nil
	}}
	e := newEnv(t, ans, Options{}, nil)
	ch := channel(KindFeishu)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "cli_1", AppSecret: "fsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.feishu.WaitConnected(time.Second))
	e.feishu.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_g", ChatType: "group", SenderOpenID: "ou_1", Text: "大家好"})
	e.feishu.PushText(imbottest.FeishuText{MessageID: "om_2", ChatID: "oc_g", ChatType: "group", SenderOpenID: "ou_1",
		Text: "@_user_1 报销", Mentions: []imbottest.FeishuMention{{Key: "@_user_1", OpenID: "ou_bot", Name: "小助手"}}})
	e.feishu.PushText(imbottest.FeishuText{MessageID: "om_3", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_2", Text: "长"})
	require.True(t, e.feishu.WaitReplies(3, 3*time.Second))
	time.Sleep(50 * time.Millisecond)
	rs := e.feishu.Replies()
	require.Len(t, rs, 3, "群里没 @ 的不回答；长回答分两条")
	byMsg := map[string][]string{}
	for _, r := range rs {
		byMsg[r.MessageID] = append(byMsg[r.MessageID], r.Markdown)
		assert.LessOrEqual(t, len(r.Markdown), 20000)
	}
	assert.Equal(t, []string{"好的：报销"}, byMsg["om_2"])
	require.Len(t, byMsg["om_3"], 2)
	assert.Equal(t, long, byMsg["om_3"][0]+byMsg["om_3"][1])
}

func TestManager_DingTalkReplyAndSystemDisconnect(t *testing.T) {
	ans := answerWith("## 年假\n\n每年 5 天", Citation{KBName: "人事", Title: "年假", Link: "/kb/1/p/a"})
	e := newEnv(t, ans, Options{PublicURL: "https://paas.example.com"}, nil)
	ch := channel(KindDingTalk)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.ding.WaitConnected(time.Second))
	e.ding.Push(imbottest.DingTalkMsg{MsgID: "d1", ConversationID: "c1", SenderStaffID: "s1", Text: "年假"})
	e.ding.Push(imbottest.DingTalkMsg{MsgID: "d2", ConversationID: "cg", Group: true, InAtList: false, SenderStaffID: "s1", Text: "闲聊"})
	require.True(t, e.ding.WaitReplies(1, 3*time.Second))
	time.Sleep(50 * time.Millisecond)
	rs := e.ding.Replies()
	require.Len(t, rs, 1)
	assert.Equal(t, "年假", rs[0].Title)
	assert.Contains(t, rs[0].Text, "[年假（人事）](https://paas.example.com/kb/1/p/a)")

	conns := e.ding.Connections()
	e.ding.Disconnect()
	require.Eventually(t, func() bool { return e.ding.Connections() > conns && e.ding.Connected() }, 3*time.Second, 5*time.Millisecond,
		"钉钉要求重连时重新建立连接")
}

func TestManager_FeishuStreamingCard(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	e.feishu.SetCardKit(true)
	ch := channel(KindFeishu)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "cli_1", AppSecret: "fsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.feishu.WaitConnected(time.Second))
	e.feishu.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_2", Text: "年假"})
	require.True(t, e.feishu.WaitCardsClosed(1, 3*time.Second))
	cards := e.feishu.Cards()
	require.Len(t, cards, 1)
	assert.Equal(t, "关于「年假」的回答", cards[0].Elements[imbot.FeishuCardElementID])
	assert.GreaterOrEqual(t, len(cards[0].Updates), 2, "回答过程中有增量更新：%v", cards[0].Updates)
	assert.Equal(t, "关于「", cards[0].Updates[0])
	rs := e.feishu.Replies()
	require.Len(t, rs, 1, "只回复一条卡片消息")
	assert.Equal(t, cards[0].ID, rs[0].CardID)
}

func TestManager_FeishuCardUnavailableFallsBack(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil) // mock 默认没开通卡片权限
	ch := channel(KindFeishu)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "cli_1", AppSecret: "fsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.feishu.WaitConnected(time.Second))
	e.feishu.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_2", Text: "年假"})
	require.True(t, e.feishu.WaitReplies(1, 3*time.Second))
	rs := e.feishu.Replies()
	assert.Equal(t, "关于「年假」的回答", rs[0].Markdown, "创建卡片失败时降级为一次性卡片消息")
	assert.Empty(t, rs[0].CardID)
	assert.Empty(t, e.feishu.Cards())
}

func TestManager_DingTalkAICard(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{}, nil)
	ch := channel(KindDingTalk)
	ch.Config["aiCardTemplateId"] = "tpl.schema"
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	e.start()
	defer e.stop(t)
	e.waitStatus(t, ch.ID, StatusConnected)
	require.True(t, e.ding.WaitConnected(time.Second))
	e.ding.Push(imbottest.DingTalkMsg{MsgID: "d1", ConversationID: "c1", SenderStaffID: "s1", Text: "年假"})
	require.True(t, e.ding.WaitCardsFinalized(1, 3*time.Second))
	cards := e.ding.Cards()
	require.Len(t, cards, 1)
	assert.Equal(t, "tpl.schema", cards[0].TemplateID)
	assert.Equal(t, "dtv1.card//IM_ROBOT.s1", cards[0].OpenSpaceID)
	assert.Equal(t, "关于「年假」的回答", cards[0].Content[imbot.DingTalkCardContentKey])
	assert.GreaterOrEqual(t, len(cards[0].Updates), 3, "占位、增量与结束：%v", cards[0].Updates)
	assert.Empty(t, e.ding.Replies())

	// 投放失败（模板不存在、没有权限）时降级为 sessionWebhook 的 Markdown。
	e.ding.SetCardFail(true)
	e.ding.Push(imbottest.DingTalkMsg{MsgID: "d2", ConversationID: "c1", SenderStaffID: "s1", Text: "报销"})
	require.True(t, e.ding.WaitReplies(1, 3*time.Second))
	assert.Equal(t, "关于「报销」的回答", e.ding.Replies()[0].Text)
}

func TestManager_LeasesGateConnections(t *testing.T) {
	leases := &fakeLeases{}
	e := newEnv(t, streamingAnswer(), Options{}, leases)
	ch := channel(KindWeCom)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "bot1", AppSecret: "wsec"})
	e.start()
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 0, e.wecom.Connections(), "没认领到租约不连接")
	leases.mu.Lock()
	leases.grant = true
	leases.mu.Unlock()
	e.waitStatus(t, ch.ID, StatusConnected)
	e.stop(t)
	leases.mu.Lock()
	defer leases.mu.Unlock()
	assert.Empty(t, leases.held, "退出时释放租约")
}

func TestManager_TestConnection(t *testing.T) {
	leases := &fakeLeases{}
	e := newEnv(t, streamingAnswer(), Options{TestTimeout: 2 * time.Second}, leases)
	running := channel(KindWeCom)
	other := channel(KindDingTalk)
	bad := channel(KindFeishu)
	e.src.set(running, other, bad)
	e.creds.put(running.ID, Credentials{AppID: "bot1", AppSecret: "wsec"})
	e.creds.put(other.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	e.creds.put(bad.ID, Credentials{AppID: "cli_1", AppSecret: "wrong"})
	ctx := context.Background()

	// 不在本实例运行：单独握手一次
	res := e.mgr.Test(ctx, other.ID)
	assert.True(t, res.OK, "%+v", res)
	assert.Equal(t, StatusConnected, res.Status)
	res = e.mgr.Test(ctx, bad.ID)
	assert.False(t, res.OK)
	assert.Contains(t, res.Message, "App ID 或 App Secret 不对")
	res = e.mgr.Test(ctx, uuid.New())
	assert.False(t, res.OK)
	assert.Equal(t, "off", res.Status)

	// 在本实例运行：立即重连并等待结果
	leases.mu.Lock()
	leases.grant = true
	leases.mu.Unlock()
	e.start()
	defer e.stop(t)
	e.waitStatus(t, running.ID, StatusConnected)
	before := e.wecom.Subscribed()
	res = e.mgr.Test(ctx, running.ID)
	assert.True(t, res.OK, "%+v", res)
	assert.Greater(t, e.wecom.Subscribed(), before, "测试连接会立即重连")
}

func TestFriendlyError(t *testing.T) {
	assert.Contains(t, friendlyError(KindDingTalk, errors.New("dial tcp: i/o timeout")), "连不上钉钉")
	assert.Contains(t, friendlyError(KindWeCom, ErrNoCredentials), "企业微信智能机器人")
}

func TestNewFactory_DingTalkCardConfig(t *testing.T) {
	f := NewFactory(FactoryConfig{})
	ch := channel(KindDingTalk)
	b, err := f(ch, Credentials{AppID: "ding1", AppSecret: "s"})
	require.NoError(t, err)
	assert.Empty(t, b.(*imbot.DingTalk).CardTemplateID, "没填模板时不用 AI 卡片")
	ch.Config[ConfigDingTalkCardTemplate] = " tpl.schema "
	ch.Config["robotCode"] = "robot1"
	b, err = f(ch, Credentials{AppID: "ding1", AppSecret: "s"})
	require.NoError(t, err)
	d := b.(*imbot.DingTalk)
	assert.Equal(t, "tpl.schema", d.CardTemplateID)
	assert.Equal(t, "robot1", d.RobotCode)
}
