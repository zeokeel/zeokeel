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

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
)

type fakeReplier struct {
	max  int
	mu   sync.Mutex
	sent []string
	err  error
}

func (r *fakeReplier) MaxBytes() int { return r.max }
func (r *fakeReplier) Send(_ context.Context, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(text) > r.max {
		return errors.New("超过上限")
	}
	r.sent = append(r.sent, text)
	return r.err
}
func (r *fakeReplier) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sent...)
}

type fakeStream struct {
	max      int
	updates  []string
	final    string
	finished bool
}

type fakeStreamer struct {
	fakeReplier
	smu     sync.Mutex
	streams []*fakeStream
	// openErr / finishErr 模拟开流失败（飞书没开通卡片权限、钉钉模板不存在）与结束失败。
	openErr   error
	finishErr error
}

func (r *fakeStreamer) OpenStream(context.Context) (imbot.Stream, error) {
	r.smu.Lock()
	defer r.smu.Unlock()
	if r.openErr != nil {
		return nil, r.openErr
	}
	s := &fakeStream{max: r.max}
	r.streams = append(r.streams, s)
	return &fakeStreamHandle{r: r, s: s}, nil
}

type fakeStreamHandle struct {
	r *fakeStreamer
	s *fakeStream
}

func (h *fakeStreamHandle) Update(_ context.Context, full string) error {
	h.r.smu.Lock()
	defer h.r.smu.Unlock()
	if h.s.finished {
		return errors.New("流已结束")
	}
	if len(full) > h.s.max {
		return errors.New("超过上限")
	}
	h.s.updates = append(h.s.updates, full)
	return nil
}

func (h *fakeStreamHandle) Finish(_ context.Context, full string) error {
	h.r.smu.Lock()
	defer h.r.smu.Unlock()
	if h.s.finished {
		return errors.New("流已结束")
	}
	if len(full) > h.s.max {
		return errors.New("超过上限")
	}
	if h.r.finishErr != nil {
		return h.r.finishErr
	}
	h.s.final, h.s.finished = full, true
	return nil
}

func (r *fakeStreamer) snapshot() []fakeStream {
	r.smu.Lock()
	defer r.smu.Unlock()
	out := make([]fakeStream, len(r.streams))
	for i, s := range r.streams {
		out[i] = *s
		out[i].updates = append([]string(nil), s.updates...)
	}
	return out
}

// answererFunc 让函数满足 BotAnswerer，并记录收到的提问。
type answererFunc struct {
	mu sync.Mutex
	qs []BotQuestion
	fn func(ctx context.Context, q BotQuestion, sink BotReplySink) error
}

func (a *answererFunc) BotAnswer(ctx context.Context, q BotQuestion, sink BotReplySink) error {
	a.mu.Lock()
	a.qs = append(a.qs, q)
	a.mu.Unlock()
	return a.fn(ctx, q, sink)
}

func (a *answererFunc) questions() []BotQuestion {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]BotQuestion(nil), a.qs...)
}

func answerWith(text string, cites ...Citation) *answererFunc {
	return &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Done(text, cites)
		return nil
	}}
}

type testSession struct {
	*session
	wg sync.WaitGroup
}

func newTestSession(t *testing.T, kind string, ans BotAnswerer, o Options) *testSession {
	t.Helper()
	ts := &testSession{}
	ch := Channel{ID: uuid.New(), BotID: uuid.New(), Kind: kind}
	ts.session = newSession(context.Background(), ch, ans, o.withDefaults(), func(name string, fn func(context.Context)) {
		ts.wg.Add(1)
		go func() { defer ts.wg.Done(); fn(context.Background()) }()
	})
	return ts
}

func TestSession_SingleAnsweredAndDeduplicated(t *testing.T) {
	ans := answerWith("年假每年 5 天。")
	s := newTestSession(t, KindDingTalk, ans, Options{})
	r := &fakeReplier{max: 6000}
	m := imbot.Message{ID: "m1", ChatID: "staff1", SenderID: "staff1", Text: "年假几天？", Kind: "text"}
	s.onMessage(m, r)
	s.onMessage(m, r) // 重推的同一条消息
	s.wg.Wait()
	qs := ans.questions()
	require.Len(t, qs, 1, "同一条消息只回答一次")
	assert.Equal(t, BotQuestion{BotID: s.ch.BotID, Channel: KindDingTalk, PeerKey: "user:staff1", Text: "年假几天？", MessageID: "m1"}, qs[0])
	assert.Equal(t, []string{"年假每年 5 天。"}, r.messages())
}

func TestSession_GroupOnlyWhenMentioned(t *testing.T) {
	ans := answerWith("好的")
	s := newTestSession(t, KindFeishu, ans, Options{})
	r := &fakeReplier{max: 20000}
	s.onMessage(imbot.Message{ID: "g1", ChatID: "oc_g", IsGroup: true, Mentioned: false, Text: "大家好", Kind: "text"}, r)
	s.onMessage(imbot.Message{ID: "g2", ChatID: "oc_g", IsGroup: true, Mentioned: true, Text: "报销流程", Kind: "text"}, r)
	s.wg.Wait()
	qs := ans.questions()
	require.Len(t, qs, 1, "群里没 @ 机器人的消息不回答")
	assert.Equal(t, "group:oc_g", qs[0].PeerKey)
	assert.True(t, qs[0].IsGroup)
	assert.Equal(t, "报销流程", qs[0].Text)
}

func TestSession_NonTextAndEmpty(t *testing.T) {
	ans := answerWith("x")
	s := newTestSession(t, KindWeCom, ans, Options{})
	r := &fakeReplier{max: 20480}
	s.onMessage(imbot.Message{ID: "i1", ChatID: "u", Kind: "image"}, r)
	s.onMessage(imbot.Message{ID: "e1", ChatID: "u", Kind: "text", Text: "   "}, r)
	s.onMessage(imbot.Message{ID: "i2", ChatID: "g", IsGroup: true, Kind: "image"}, r) // 群里没 @ 的图片不理
	s.wg.Wait()
	assert.Empty(t, ans.questions())
	assert.Equal(t, []string{textOnlyHint}, r.messages())
}

func TestSession_LongAnswerSplitWithCitations(t *testing.T) {
	para := strings.Repeat("制度说明。", 100) // 1500 字节
	ans := answerWith(para+"\n\n"+para+"\n\n"+para,
		Citation{KBName: "人事制度", Title: "年假", Link: "/kb/1/p/leave"},
		Citation{KBName: "人事制度", Path: "报销.md"})
	s := newTestSession(t, KindDingTalk, ans, Options{PublicURL: "https://paas.example.com/"})
	r := &fakeReplier{max: 2000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	msgs := r.messages()
	require.Len(t, msgs, 3)
	for _, m := range msgs {
		assert.LessOrEqual(t, len(m), 2000)
	}
	last := msgs[2]
	assert.Contains(t, last, "参考")
	assert.Contains(t, last, "[年假（人事制度）](https://paas.example.com/kb/1/p/leave)")
	assert.Contains(t, last, "报销.md（人事制度）")
}

func TestSession_FailuresAndDuplicates(t *testing.T) {
	failing := &answererFunc{fn: func(context.Context, BotQuestion, BotReplySink) error { return errors.New("模型不可用") }}
	s := newTestSession(t, KindFeishu, failing, Options{})
	r := &fakeReplier{max: 20000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Equal(t, []string{failText}, r.messages(), "没有 Done 的失败回复固定提示")

	answeredThenErr := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Done("抱歉，我暂时无法回答，请稍后再试。", nil)
		return errors.New("额度不足")
	}}
	s = newTestSession(t, KindFeishu, answeredThenErr, Options{})
	r = &fakeReplier{max: 20000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Equal(t, []string{"抱歉，我暂时无法回答，请稍后再试。"}, r.messages(), "已经 Done 的只发问答服务给的提示")

	dup := &answererFunc{fn: func(context.Context, BotQuestion, BotReplySink) error { return ErrDuplicate }}
	s = newTestSession(t, KindFeishu, dup, Options{})
	r = &fakeReplier{max: 20000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Empty(t, r.messages(), "问答服务判定重复时不回复")
}

func TestSession_BusyWhenTooManyConcurrent(t *testing.T) {
	release := make(chan struct{})
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		<-release
		sink.Done("答", nil)
		return nil
	}}
	s := newTestSession(t, KindFeishu, ans, Options{MaxConcurrent: 1})
	r := &fakeReplier{max: 20000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q1", Kind: "text"}, r)
	require.Eventually(t, func() bool { return len(ans.questions()) == 1 }, time.Second, time.Millisecond)
	s.onMessage(imbot.Message{ID: "m2", ChatID: "u2", Text: "q2", Kind: "text"}, r)
	require.Eventually(t, func() bool { return len(r.messages()) == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, busyText, r.messages()[0])
	close(release)
	s.wg.Wait()
	assert.Equal(t, []string{busyText, "答"}, r.messages())
}

func TestSession_TimeoutGivesFailText(t *testing.T) {
	ans := &answererFunc{fn: func(ctx context.Context, _ BotQuestion, _ BotReplySink) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	s := newTestSession(t, KindDingTalk, ans, Options{AnswerTimeout: 30 * time.Millisecond})
	r := &fakeReplier{max: 6000}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Equal(t, []string{failText}, r.messages())
}

func TestSession_StreamingPlaceholderDeltasAndFinish(t *testing.T) {
	step := make(chan struct{})
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Delta("年假")
		<-step
		sink.Delta("每年")
		sink.Delta(" 5 天")
		sink.Done("年假每年 5 天", []Citation{{KBName: "人事", Title: "年假"}})
		return nil
	}}
	s := newTestSession(t, KindWeCom, ans, Options{StreamInterval: time.Nanosecond})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 20480}}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	require.Eventually(t, func() bool {
		ss := r.snapshot()
		return len(ss) == 1 && len(ss[0].updates) >= 2
	}, time.Second, time.Millisecond)
	close(step)
	s.wg.Wait()
	ss := r.snapshot()
	require.Len(t, ss, 1)
	assert.Equal(t, streamPlaceholder, ss[0].updates[0], "先显示正在查找")
	assert.Equal(t, "年假", ss[0].updates[1])
	assert.True(t, ss[0].finished)
	assert.True(t, strings.HasPrefix(ss[0].final, "年假每年 5 天"))
	assert.Contains(t, ss[0].final, "参考")
	assert.Empty(t, r.messages(), "流式渠道不另发普通消息")
}

func TestSession_StreamingThrottled(t *testing.T) {
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		for i := 0; i < 50; i++ {
			sink.Delta("字")
		}
		sink.Done(strings.Repeat("字", 50), nil)
		return nil
	}}
	s := newTestSession(t, KindWeCom, ans, Options{StreamInterval: time.Hour})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 20480}}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	ss := r.snapshot()
	require.Len(t, ss, 1)
	assert.LessOrEqual(t, len(ss[0].updates), 2, "刷新间隔内不重复推送：%v", ss[0].updates)
	assert.Equal(t, strings.Repeat("字", 50), ss[0].final)
}

func TestSession_StreamingOverflowOpensNewStreams(t *testing.T) {
	para := strings.Repeat("内容", 30) // 180 字节
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		var all strings.Builder
		for i := 0; i < 6; i++ {
			d := para + "\n\n"
			all.WriteString(d)
			sink.Delta(d)
		}
		sink.Done(all.String(), nil)
		return nil
	}}
	s := newTestSession(t, KindWeCom, ans, Options{StreamInterval: time.Nanosecond})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 400}}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	ss := r.snapshot()
	require.GreaterOrEqual(t, len(ss), 3)
	var joined []string
	for i, st := range ss {
		assert.True(t, st.finished, "第 %d 个流要结束", i)
		assert.LessOrEqual(t, len(st.final), 400)
		joined = append(joined, st.final)
	}
	assert.Equal(t, strings.Count(strings.Join(joined, "\n\n"), para), 6, "内容不丢不重")
}

func TestSession_StreamingInterrupted(t *testing.T) {
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Delta("已经说了一半")
		return errors.New("模型断开")
	}}
	s := newTestSession(t, KindWeCom, ans, Options{StreamInterval: time.Nanosecond})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 20480}}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	ss := r.snapshot()
	require.Len(t, ss, 1)
	assert.True(t, ss[0].finished)
	assert.Equal(t, "已经说了一半"+interruptedNote, ss[0].final)

	empty := &answererFunc{fn: func(context.Context, BotQuestion, BotReplySink) error { return errors.New("x") }}
	s = newTestSession(t, KindWeCom, empty, Options{StreamInterval: time.Nanosecond})
	r = &fakeStreamer{fakeReplier: fakeReplier{max: 20480}}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	ss = r.snapshot()
	require.Len(t, ss, 1)
	assert.Equal(t, failText, ss[0].final, "什么都没说出来就失败时结束为固定提示")
}

func TestSession_StreamingOpenFailsFallsBackToOnce(t *testing.T) {
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Delta("年假")
		sink.Done("年假每年 5 天", []Citation{{KBName: "人事", Title: "年假"}})
		return nil
	}}
	s := newTestSession(t, KindFeishu, ans, Options{StreamInterval: time.Nanosecond})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 20000}, openErr: errors.New("飞书拒绝创建流式卡片（99991672 Access denied）")}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Empty(t, r.snapshot())
	msgs := r.messages()
	require.Len(t, msgs, 1, "开流失败时降级为一次性消息")
	assert.True(t, strings.HasPrefix(msgs[0], "年假每年 5 天"))
	assert.Contains(t, msgs[0], "参考")

	// 回答失败且开流失败：一次性回复失败提示。
	fail := &answererFunc{fn: func(context.Context, BotQuestion, BotReplySink) error { return errors.New("x") }}
	s = newTestSession(t, KindFeishu, fail, Options{StreamInterval: time.Nanosecond})
	r = &fakeStreamer{fakeReplier: fakeReplier{max: 20000}, openErr: imbot.ErrStreamUnavailable}
	s.onMessage(imbot.Message{ID: "m2", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	assert.Equal(t, []string{failText}, r.messages())
}

func TestSession_StreamingFinishFailsFallsBackToOnce(t *testing.T) {
	ans := &answererFunc{fn: func(_ context.Context, _ BotQuestion, sink BotReplySink) error {
		sink.Delta("年假")
		sink.Done("年假每年 5 天", nil)
		return nil
	}}
	s := newTestSession(t, KindDingTalk, ans, Options{StreamInterval: time.Nanosecond})
	r := &fakeStreamer{fakeReplier: fakeReplier{max: 6000}, finishErr: errors.New("钉钉拒绝结束 AI 卡片（HTTP 500）")}
	s.onMessage(imbot.Message{ID: "m1", ChatID: "u", Text: "q", Kind: "text"}, r)
	s.wg.Wait()
	require.Len(t, r.snapshot(), 1)
	assert.Equal(t, []string{"年假每年 5 天"}, r.messages(), "结束卡片失败时把完整回答另发一条消息")
}

func TestFormatCitations(t *testing.T) {
	assert.Equal(t, "", formatCitations(nil, ""))
	got := formatCitations([]Citation{{KBName: "库", Title: "页", Link: "https://x/y"}, {Title: "无链接"}}, "")
	assert.Equal(t, "**参考**\n1. [页（库）](https://x/y)\n2. 无链接", got)
	got = formatCitations([]Citation{{Title: "相对", Link: "/kb/p"}}, "")
	assert.Equal(t, "**参考**\n1. 相对", got, "没有平台地址时相对链接不可点，只写标题")
}
