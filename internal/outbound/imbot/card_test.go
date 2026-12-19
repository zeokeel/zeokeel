package imbot_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/outbound/imbot/imbottest"
)

// feishuReplierFor 连上 mock 并推一条消息，返回它的回复器。
func feishuReplierFor(t *testing.T, m *imbottest.Feishu) imbot.Replier {
	t.Helper()
	var c collector
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready, done := runBot(ctx, newFeishu(t, m, "sec"), c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	m.PushText(imbottest.FeishuText{MessageID: "om_1", ChatID: "oc_p", ChatType: "p2p", SenderOpenID: "ou_u1", Text: "q"})
	_, reps := c.wait(t, 1)
	return reps[0]
}

func TestFeishu_StreamingCard(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	m.SetCardKit(true)
	r := feishuReplierFor(t, m)
	st, ok := r.(imbot.Streamer)
	require.True(t, ok, "飞书支持流式卡片")
	ctx := context.Background()
	s, err := st.OpenStream(ctx)
	require.NoError(t, err)

	cards := m.Cards()
	require.Len(t, cards, 1, "先创建卡片实体")
	assert.True(t, cards[0].Streaming, "创建时开启流式模式")
	var card struct {
		Schema string `json:"schema"`
	}
	require.NoError(t, json.Unmarshal([]byte(cards[0].Data), &card))
	assert.Equal(t, "2.0", card.Schema)
	_, hasEl := cards[0].Elements[imbot.FeishuCardElementID]
	assert.True(t, hasEl, "markdown 组件带 element_id")
	rs := m.Replies()
	require.Len(t, rs, 1, "再用卡片 ID 回复原消息")
	assert.Equal(t, "om_1", rs[0].MessageID)
	assert.Equal(t, "interactive", rs[0].MsgType)
	assert.Equal(t, cards[0].ID, rs[0].CardID)

	require.NoError(t, s.Update(ctx, "正在查找资料…"))
	require.NoError(t, s.Update(ctx, "年假"))
	require.NoError(t, s.Update(ctx, "年假"), "内容没变不再调用")
	require.NoError(t, s.Update(ctx, "年假 5 天"))
	require.NoError(t, s.Finish(ctx, "年假 5 天。\n\n**参考**"))

	cards = m.Cards()
	assert.Equal(t, []string{"年假", "年假 5 天", "年假 5 天。\n\n**参考**"}, cards[0].Updates, "与创建时相同的占位文字不重复发送")
	assert.Equal(t, "年假 5 天。\n\n**参考**", cards[0].Elements[imbot.FeishuCardElementID])
	assert.False(t, cards[0].Streaming, "结束时关闭流式模式")
	assert.Equal(t, "年假 5 天。", cards[0].Summary, "结束时摘要改为回答开头")
	for i := 1; i < len(cards[0].Sequences); i++ {
		assert.Greater(t, cards[0].Sequences[i], cards[0].Sequences[i-1], "sequence 严格递增")
	}
	assert.Len(t, m.Replies(), 1, "流式过程只发一条消息")
}

func TestFeishu_StreamingCardUnavailable(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec") // 默认没开通卡片权限
	defer m.Close()
	r := feishuReplierFor(t, m)
	st := r.(imbot.Streamer)
	_, err := st.OpenStream(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "99991672")
	assert.Empty(t, m.Replies(), "创建卡片失败时不发消息")
	assert.Empty(t, m.Cards())

	// 失败后一段时间内不再尝试（避免每条消息都先失败一次）。
	m.SetCardKit(true)
	_, err = st.OpenStream(context.Background())
	require.ErrorIs(t, err, imbot.ErrStreamUnavailable)
	assert.Empty(t, m.Cards())
}

func TestFeishu_StreamingCardUpdateFails(t *testing.T) {
	m := imbottest.NewFeishu("cli_1", "sec")
	defer m.Close()
	m.SetCardKit(true)
	r := feishuReplierFor(t, m)
	s, err := r.(imbot.Streamer).OpenStream(context.Background())
	require.NoError(t, err)
	m.SetCardUpdateCode(300320)
	err = s.Update(context.Background(), "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "300320")
}

// newDingCard 返回配置了 AI 卡片模板的钉钉客户端。
func newDingCard(t *testing.T, m *imbottest.DingTalk) *imbot.DingTalk {
	t.Helper()
	b := newDingTalk(t, m, "sec")
	api := imapi.New(newOutbound(t))
	api.DingTalk.APIBaseURL = m.URL()
	b.Tokens = api.DingTalk
	b.CardTemplateID = "tpl.schema"
	return b
}

func dingRepliers(t *testing.T, m *imbottest.DingTalk, b *imbot.DingTalk, msgs ...imbottest.DingTalkMsg) []imbot.Replier {
	t.Helper()
	var c collector
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready, done := runBot(ctx, b, c.handle)
	waitReady(t, ready, done)
	require.True(t, m.WaitConnected(time.Second))
	for _, msg := range msgs {
		m.Push(msg)
	}
	_, reps := c.wait(t, len(msgs))
	return reps
}

func TestDingTalk_AICard(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	reps := dingRepliers(t, m, newDingCard(t, m),
		imbottest.DingTalkMsg{MsgID: "m1", ConversationID: "cid1", SenderStaffID: "staff1", Text: "q"},
		imbottest.DingTalkMsg{MsgID: "m2", ConversationID: "cidG", Group: true, InAtList: true, SenderStaffID: "staff2", Text: "q"})
	ctx := context.Background()

	s1, err := reps[0].(imbot.Streamer).OpenStream(ctx)
	require.NoError(t, err)
	require.NoError(t, s1.Update(ctx, "年假"))
	require.NoError(t, s1.Update(ctx, "年假 5 天"))
	require.NoError(t, s1.Finish(ctx, "年假 5 天。"))
	s2, err := reps[1].(imbot.Streamer).OpenStream(ctx)
	require.NoError(t, err)
	require.NoError(t, s2.Finish(ctx, "群里的回答"))

	cards := m.Cards()
	require.Len(t, cards, 2)
	assert.Equal(t, "tpl.schema", cards[0].TemplateID)
	assert.Equal(t, "STREAM", cards[0].CallbackType)
	assert.Equal(t, "dtv1.card//IM_ROBOT.staff1", cards[0].OpenSpaceID, "单聊投放到与员工的机器人会话")
	assert.Equal(t, "dtv1.card//IM_GROUP.cidG", cards[1].OpenSpaceID, "群聊投放到群")
	assert.Equal(t, "ding1", cards[0].RobotCode, "机器人编码默认取消息里的 robotCode")
	assert.NotEqual(t, cards[0].OutTrackID, cards[1].OutTrackID)
	require.Len(t, cards[0].Updates, 3)
	for _, u := range cards[0].Updates {
		assert.Equal(t, imbot.DingTalkCardContentKey, u.Key)
		assert.True(t, u.IsFull, "每次传全量")
		assert.NotEmpty(t, u.GUID)
	}
	assert.False(t, cards[0].Updates[1].IsFinalize)
	assert.True(t, cards[0].Updates[2].IsFinalize, "结束时 isFinalize")
	assert.True(t, cards[0].Finalized)
	assert.Equal(t, "年假 5 天。", cards[0].Content[imbot.DingTalkCardContentKey])
	assert.Equal(t, "群里的回答", cards[1].Content[imbot.DingTalkCardContentKey])
	assert.Empty(t, m.Replies(), "卡片回复不再走 sessionWebhook")
}

func TestDingTalk_AICardRequiresTemplateAndFails(t *testing.T) {
	m := imbottest.NewDingTalk("ding1", "sec")
	defer m.Close()
	plain := dingRepliers(t, m, newDingTalk(t, m, "sec"), imbottest.DingTalkMsg{MsgID: "m0", ConversationID: "c", SenderStaffID: "s", Text: "q"})
	_, streams := plain[0].(imbot.Streamer)
	assert.False(t, streams, "没有配置 AI 卡片模板时一次性回复 Markdown")

	m2 := imbottest.NewDingTalk("ding1", "sec")
	defer m2.Close()
	m2.SetCardFail(true)
	reps := dingRepliers(t, m2, newDingCard(t, m2),
		imbottest.DingTalkMsg{MsgID: "m1", ConversationID: "cid1", SenderStaffID: "staff1", Text: "q"},
		imbottest.DingTalkMsg{MsgID: "m2", ConversationID: "cid1", SenderID: "$enc", Text: "q"})
	_, err := reps[0].(imbot.Streamer).OpenStream(context.Background())
	require.Error(t, err, "投放失败时报错，由调用方降级")
	assert.Contains(t, err.Error(), "param.invalid")
	m2.SetCardFail(false)
	_, err = reps[1].(imbot.Streamer).OpenStream(context.Background())
	require.Error(t, err, "单聊没有员工 ID 时不能投放卡片")
	assert.Empty(t, m2.Cards())
}
