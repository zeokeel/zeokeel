package botchannel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
)

// 回复给提问人的固定文字（第 23.6.3.1 节）。
const (
	textOnlyHint      = "目前只能回答文字问题，请把问题用文字发给我。"
	busyText          = "现在提问的人有点多，请稍后再问。"
	failText          = "抱歉，暂时没能回答，请稍后再试。"
	streamPlaceholder = "正在查找资料…"
	interruptedNote   = "\n\n（回答中断，请重新提问）"
)

// Options 是渠道层的运行参数（零值取默认）。
type Options struct {
	// InstanceID 是本实例标识（租约持有人）。
	InstanceID string
	// SyncInterval 是同步启用渠道与续约的间隔，默认 15 秒；LeaseTTL 是租约时长，默认 60 秒。
	SyncInterval time.Duration
	LeaseTTL     time.Duration
	// BackoffMin / BackoffMax 是重连退避，默认 1 秒 / 60 秒；连接保持 StableAfter（默认 1 分钟）以上后退避归零。
	BackoffMin  time.Duration
	BackoffMax  time.Duration
	StableAfter time.Duration
	// TestTimeout 是"测试连接"的最长等待，默认 10 秒。
	TestTimeout time.Duration
	// MaxConcurrent 是每个渠道同时回答的问题数，默认 8。
	MaxConcurrent int
	// AnswerTimeout 是单次回答的最长时间，默认 9 分钟（企业微信流式 10 分钟内必须结束）。
	AnswerTimeout time.Duration
	// StreamInterval 是流式刷新的最短间隔，默认 1 秒。
	StreamInterval time.Duration
	// PublicURL 是平台对外地址，用来把引用的站内相对链接补全为可点击的地址。
	PublicURL string
	// SeenLimit / SeenTTL 是内存去重的容量与时长，默认 2000 条 / 24 小时。
	SeenLimit int
	SeenTTL   time.Duration
	Now       func() time.Time
	Logger    *slog.Logger
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.SyncInterval, 15*time.Second)
	def(&o.LeaseTTL, 60*time.Second)
	def(&o.BackoffMin, time.Second)
	def(&o.BackoffMax, 60*time.Second)
	def(&o.StableAfter, time.Minute)
	def(&o.TestTimeout, 10*time.Second)
	def(&o.AnswerTimeout, 9*time.Minute)
	def(&o.StreamInterval, time.Second)
	def(&o.SeenTTL, 24*time.Hour)
	if o.MaxConcurrent <= 0 {
		o.MaxConcurrent = 8
	}
	if o.SeenLimit <= 0 {
		o.SeenLimit = 2000
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return o
}

// spawnFunc 在后台运行 fn（由管理器用 internal/run 实现）。
type spawnFunc func(name string, fn func(ctx context.Context))

// session 处理一个渠道连接上的入站消息：去重、过滤、限流、调用问答服务、回复。
type session struct {
	ctx   context.Context
	ch    Channel
	ans   BotAnswerer
	o     Options
	seen  *seenSet
	sem   chan struct{}
	spawn spawnFunc
}

func newSession(ctx context.Context, ch Channel, ans BotAnswerer, o Options, spawn spawnFunc) *session {
	return &session{ctx: ctx, ch: ch, ans: ans, o: o, seen: newSeenSet(o.SeenLimit, o.SeenTTL, o.Now),
		sem: make(chan struct{}, o.MaxConcurrent), spawn: spawn}
}

// onMessage 是 imbot.Handler：由读循环同步调用，耗时工作都交给后台。
func (s *session) onMessage(m imbot.Message, r imbot.Replier) {
	if m.IsGroup && !m.Mentioned {
		return // 群聊只响应 @ 机器人
	}
	if m.ID != "" && !s.seen.add(m.ID) {
		return
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		if m.Kind != "" && m.Kind != "text" {
			s.spawn("botchannel-hint", func(ctx context.Context) { s.send(ctx, r, textOnlyHint) })
		}
		return
	}
	select {
	case s.sem <- struct{}{}:
	default:
		s.spawn("botchannel-busy", func(ctx context.Context) { s.send(ctx, r, busyText) })
		return
	}
	s.spawn("botchannel-answer", func(ctx context.Context) {
		defer func() { <-s.sem }()
		s.answer(ctx, m, text, r)
	})
}

func (s *session) send(ctx context.Context, r imbot.Replier, text string) {
	for _, part := range SplitText(text, r.MaxBytes()) {
		if err := r.Send(ctx, part); err != nil {
			s.o.Logger.Warn("机器人渠道回复失败", "channel", s.ch.ID, "kind", s.ch.Kind, "err", err)
			return
		}
	}
}

func peerKey(m imbot.Message) string {
	if m.IsGroup {
		return "group:" + m.ChatID
	}
	return "user:" + m.ChatID
}

func (s *session) answer(ctx context.Context, m imbot.Message, text string, r imbot.Replier) {
	actx, cancel := context.WithTimeout(ctx, s.o.AnswerTimeout)
	defer cancel()
	q := BotQuestion{BotID: s.ch.BotID, Channel: s.ch.Kind, PeerKey: peerKey(m), IsGroup: m.IsGroup, Text: text, MessageID: m.ID}
	var sink replySink
	if st, ok := r.(imbot.Streamer); ok {
		sink = newStreamSink(actx, st, r.MaxBytes(), s.o)
	} else {
		sink = &onceSink{}
	}
	err := s.ans.BotAnswer(actx, q, sink)
	if errors.Is(err, ErrDuplicate) {
		sink.abort(ctx)
		return
	}
	if err != nil {
		s.o.Logger.Warn("机器人回答失败", "channel", s.ch.ID, "kind", s.ch.Kind, "err", err)
	}
	// 回复用渠道的上下文（不受回答超时影响），给几秒完成发送。
	rctx, rcancel := context.WithTimeout(ctx, 30*time.Second)
	defer rcancel()
	if err := sink.finish(rctx, r, s.o.PublicURL); err != nil {
		s.o.Logger.Warn("机器人渠道回复失败", "channel", s.ch.ID, "kind", s.ch.Kind, "err", err)
	}
}

// replySink 是 BotReplySink 加上收尾。
type replySink interface {
	BotReplySink
	// finish 发出最终回复；没有收到 Done 时回复失败提示（流式为中断提示）。
	finish(ctx context.Context, r imbot.Replier, publicURL string) error
	// abort 放弃回复（重复消息）。
	abort(ctx context.Context)
}

// onceSink 用于不支持流式的渠道：等 Done 后按上限分条发出。
type onceSink struct {
	mu    sync.Mutex
	done  bool
	final string
	cites []Citation
}

func (k *onceSink) Delta(string) {}

func (k *onceSink) Done(final string, cites []Citation) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.done, k.final, k.cites = true, final, cites
}

func (k *onceSink) abort(context.Context) {}

func (k *onceSink) finish(ctx context.Context, r imbot.Replier, publicURL string) error {
	k.mu.Lock()
	text := failText
	if k.done {
		text = joinAnswer(k.final, formatCitations(k.cites, publicURL))
	}
	k.mu.Unlock()
	return sendParts(ctx, r, text)
}

func joinAnswer(answer, refs string) string {
	answer = strings.TrimSpace(answer)
	if refs == "" {
		return answer
	}
	if answer == "" {
		return refs
	}
	return answer + "\n\n" + refs
}

// formatCitations 把引用写成 Markdown 编号列表；站内相对链接用 publicURL 补全，补不全时只写标题。
func formatCitations(cites []Citation, publicURL string) string {
	if len(cites) == 0 {
		return ""
	}
	base := strings.TrimRight(publicURL, "/")
	lines := []string{"**参考**"}
	for i, c := range cites {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = strings.TrimSpace(c.Path)
		}
		if title == "" {
			title = "知识库页面"
		}
		if c.KBName != "" {
			title += "（" + c.KBName + "）"
		}
		link := strings.TrimSpace(c.Link)
		switch {
		case strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://"):
		case strings.HasPrefix(link, "/") && base != "":
			link = base + link
		default:
			link = ""
		}
		if link != "" {
			lines = append(lines, fmt.Sprintf("%d. [%s](%s)", i+1, title, link))
		} else {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, title))
		}
	}
	return strings.Join(lines, "\n")
}

// streamSink 用于支持流式的渠道（企业微信原生流式、飞书流式卡片、钉钉 AI 卡片）：开流先显示"正在查找资料…"，按间隔刷新全量内容；
// 当前流超过上限时结束它并开新流续写（ADR-400）。Delta / Done 由问答服务同步调用。
type streamSink struct {
	ctx      context.Context
	st       imbot.Streamer
	max      int
	o        Options
	mu       sync.Mutex
	cur      imbot.Stream
	tail     string // 当前流要显示的内容
	streamed string // 全部 Delta 之和
	frozen   bool   // 是否已有结束的流（内容已定格）
	last     time.Time
	done     bool
	final    string
	cites    []Citation
	err      error
}

func newStreamSink(ctx context.Context, st imbot.Streamer, max int, o Options) *streamSink {
	k := &streamSink{ctx: ctx, st: st, max: max, o: o}
	k.cur, k.err = st.OpenStream(ctx)
	if k.err == nil {
		k.err = k.cur.Update(ctx, streamPlaceholder)
		k.last = o.Now()
	}
	return k
}

func (k *streamSink) Delta(text string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil || k.done {
		return
	}
	k.streamed += text
	k.tail += text
	if err := k.rollover(k.ctx); err != nil {
		k.err = err
		return
	}
	if now := k.o.Now(); now.Sub(k.last) >= k.o.StreamInterval && strings.TrimSpace(k.tail) != "" {
		k.err = k.cur.Update(k.ctx, k.tail)
		k.last = now
	}
}

// rollover 在当前内容超过上限时结束当前流、开新流（调用方持有锁）。
func (k *streamSink) rollover(ctx context.Context) error {
	for len(k.tail) > k.max {
		head, rest := splitFirst(k.tail, k.max)
		if err := k.cur.Finish(ctx, head); err != nil {
			return err
		}
		k.frozen = true
		s, err := k.st.OpenStream(ctx)
		if err != nil {
			return err
		}
		k.cur, k.tail = s, rest
	}
	return nil
}

func (k *streamSink) Done(final string, cites []Citation) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.done, k.final, k.cites = true, final, cites
}

func (k *streamSink) abort(ctx context.Context) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err == nil && k.cur != nil {
		_ = k.cur.Finish(ctx, "这条消息已经回答过。")
	}
}

func (k *streamSink) finish(ctx context.Context, r imbot.Replier, publicURL string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur == nil {
		// 开流失败（飞书没开通卡片权限、钉钉模板不存在等）：降级为一次性消息（ADR-477）。
		k.o.Logger.Info("机器人渠道流式回复不可用，改为一次性回复", "err", k.err)
		text := failText
		if k.done {
			text = joinAnswer(k.final, formatCitations(k.cites, publicURL))
		}
		return sendParts(ctx, r, text)
	}
	switch {
	case !k.done && strings.TrimSpace(k.tail) == "" && !k.frozen:
		k.tail = failText
	case !k.done:
		k.tail = strings.TrimRight(k.tail, " \n") + interruptedNote
	case !k.frozen:
		// 还没有定格的流：用完整回答整体替换（问答服务的 final 可能与增量不同，例如查不到时的提示语）。
		k.tail = joinAnswer(k.final, formatCitations(k.cites, publicURL))
	default:
		if strings.HasPrefix(k.final, k.streamed) {
			k.tail += k.final[len(k.streamed):]
		}
		k.tail = joinAnswer(k.tail, formatCitations(k.cites, publicURL))
	}
	if err := k.rollover(ctx); err != nil {
		return k.fallback(ctx, r, err)
	}
	if strings.TrimSpace(k.tail) == "" {
		k.tail = failText
	}
	if err := k.cur.Finish(ctx, k.tail); err != nil {
		return k.fallback(ctx, r, err)
	}
	return nil
}

// fallback 在结束流失败时把还没定格的内容另发为一次性消息（调用方持有锁；ADR-477）。
func (k *streamSink) fallback(ctx context.Context, r imbot.Replier, cause error) error {
	k.o.Logger.Warn("机器人渠道结束流式回复失败，改为一次性消息", "err", cause)
	if err := sendParts(ctx, r, k.tail); err != nil {
		return fmt.Errorf("结束流式回复失败（%v），改发一次性消息也失败: %w", cause, err)
	}
	return nil
}

// sendParts 按渠道上限分条发出一段文字。
func sendParts(ctx context.Context, r imbot.Replier, text string) error {
	for _, part := range SplitText(text, r.MaxBytes()) {
		if err := r.Send(ctx, part); err != nil {
			return err
		}
	}
	return nil
}
