package platform

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/run"
)

// TaskEventAssistantThinkingDelta 是模型思考 / 推理内容的增量（seq / index / text[, truncated]；ADR-325）。
// 与正文分开外送，不进入 assistant_message；旧客户端忽略未知事件。
const TaskEventAssistantThinkingDelta = "assistant_thinking_delta"

const (
	// agentThinkingMaxBytes 是每回合外送思考内容的上限（超出部分不外送，最后一条带 truncated）。
	agentThinkingMaxBytes = 16 * 1024
	// agentStreamEventMaxBytes 是单条增量事件的文本上限（事件负载上限 64KB，留足余量）。
	agentStreamEventMaxBytes = 16 * 1024
)

// agentStreamEvent 是一条待写出的增量事件。
type agentStreamEvent struct {
	Type    string
	Payload map[string]any
}

// agentTurnStream 把一个回合的模型增量异步、批量地写出（ADR-326）：
// 读流回调（Text / Thinking）只追加内存缓冲，不碰数据库；后台写出协程按间隔或缓冲字节数把正文与思考合并成一批，
// 交给 emit（一批一个事务）。写出期间到达的增量并入下一批，数据库变慢不会反压模型读流。
type agentTurnStream struct {
	seq      int
	emit     func(context.Context, []agentStreamEvent)
	interval time.Duration
	maxBytes int

	mu         sync.Mutex
	text       strings.Builder
	thinking   strings.Builder
	textIdx    int
	thinkIdx   int
	thinkTotal int  // 已接收（计入上限）的思考字节数
	thinkCut   bool // 已达上限：后续思考丢弃
	cutMarked  bool // truncated 已写出
	closed     bool

	wake chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// startAgentTurnStream 启动回合的写出协程。ctx 只用于写出（调用方应传 WithoutCancel 的上下文，取消后仍写完已收到的增量）。
func startAgentTurnStream(ctx context.Context, seq int, emit func(context.Context, []agentStreamEvent), interval time.Duration, maxBytes int) *agentTurnStream {
	s := &agentTurnStream{seq: seq, emit: emit, interval: interval, maxBytes: maxBytes,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	run.Go(ctx, "agent-turn-stream", func(ctx context.Context) error {
		defer close(s.done)
		s.loop(ctx)
		return nil
	}, run.LogError)
	return s
}

// Text 追加正文增量（读流回调，不阻塞）。
func (s *agentTurnStream) Text(t string) {
	if t == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.text.WriteString(t)
	full := s.pendingLocked() >= s.maxBytes
	s.mu.Unlock()
	if full {
		wakeChan(s.wake)
	}
}

// Thinking 追加思考增量（读流回调，不阻塞）；每回合超过 agentThinkingMaxBytes 的部分丢弃。
func (s *agentTurnStream) Thinking(t string) {
	if t == "" {
		return
	}
	s.mu.Lock()
	if s.closed || s.thinkCut {
		s.mu.Unlock()
		return
	}
	if room := agentThinkingMaxBytes - s.thinkTotal; len(t) > room {
		t = truncateUTF8(t, room)
		s.thinkCut = true
	}
	s.thinking.WriteString(t)
	s.thinkTotal += len(t)
	full := s.pendingLocked() >= s.maxBytes || s.thinkCut
	s.mu.Unlock()
	if full {
		wakeChan(s.wake)
	}
}

// Close 停止接收并等待最后一批写完（幂等）。回合结束时先 Close 再写 assistant_message，保证事件顺序。
func (s *agentTurnStream) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.stop)
	})
	<-s.done
}

func (s *agentTurnStream) pendingLocked() int { return s.text.Len() + s.thinking.Len() }

func (s *agentTurnStream) loop(ctx context.Context) {
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			s.flush(ctx)
			return
		case <-t.C:
		case <-s.wake:
		}
		s.flush(ctx)
	}
}

// flush 取出缓冲（锁内）并写出（锁外）。思考在前：同一回合模型先思考后作答。
func (s *agentTurnStream) flush(ctx context.Context) {
	s.mu.Lock()
	think, text := s.thinking.String(), s.text.String()
	s.thinking.Reset()
	s.text.Reset()
	markCut := s.thinkCut && !s.cutMarked
	if markCut {
		s.cutMarked = true
	}
	var evs []agentStreamEvent
	thinkParts := splitUTF8(think, agentStreamEventMaxBytes)
	for i, part := range thinkParts {
		p := map[string]any{"seq": s.seq, "index": s.thinkIdx, "text": part}
		if markCut && i == len(thinkParts)-1 {
			p["truncated"] = true
			markCut = false
		}
		evs = append(evs, agentStreamEvent{Type: TaskEventAssistantThinkingDelta, Payload: p})
		s.thinkIdx++
	}
	if markCut { // 达到上限时缓冲恰好为空：单独补一条空文本的 truncated 标记
		evs = append(evs, agentStreamEvent{Type: TaskEventAssistantThinkingDelta,
			Payload: map[string]any{"seq": s.seq, "index": s.thinkIdx, "text": "", "truncated": true}})
		s.thinkIdx++
	}
	for _, part := range splitUTF8(text, agentStreamEventMaxBytes) {
		evs = append(evs, agentStreamEvent{Type: TaskEventAssistantDelta,
			Payload: map[string]any{"seq": s.seq, "index": s.textIdx, "text": part}})
		s.textIdx++
	}
	s.mu.Unlock()
	if len(evs) > 0 {
		s.emit(ctx, evs)
	}
}

// truncateUTF8 截取不超过 n 字节且不切断字符的前缀。
func truncateUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// splitUTF8 把 s 按不超过 n 字节、不切断字符拆分；空串返回 nil。
func splitUTF8(s string, n int) []string {
	var out []string
	for s != "" {
		part := truncateUTF8(s, n)
		if part == "" { // n 小于单个字符宽度：至少取一个字符
			_, w := utf8.DecodeRuneInString(s)
			part = s[:w]
		}
		out = append(out, part)
		s = s[len(part):]
	}
	return out
}

type agentThinkingSinkKey struct{}

// WithAgentThinkingSink 返回携带思考回调的上下文（ADR-325）：AgentModel 实现在模型返回思考 / 推理内容时调用。
// AgentModel 接口不变；cmd/zeokeel 的适配器把它桥接到 assistant.WithThinkingSink。
func WithAgentThinkingSink(ctx context.Context, fn func(string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, agentThinkingSinkKey{}, fn)
}

// AgentThinkingSinkFrom 返回上下文中的思考回调，没有时为 nil。
func AgentThinkingSinkFrom(ctx context.Context) func(string) {
	fn, _ := ctx.Value(agentThinkingSinkKey{}).(func(string))
	return fn
}

// agentStreamEmitter 返回把一批增量在一个平台事务里写入的 emit（ADR-326）；失败只记日志（增量丢失不影响整段回复）。
func (s *Service) agentStreamEmitter(taskID uuid.UUID) func(context.Context, []agentStreamEvent) {
	return func(ctx context.Context, evs []agentStreamEvent) {
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err := s.platformWrite(wctx, func(ctx context.Context, tx pgx.Tx) error {
			now := s.d.Now()
			for _, ev := range evs {
				if _, err := s.appendTaskEventTx(ctx, tx, taskID, ev.Type, ev.Payload, now); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil && s.d.Logger != nil {
			s.d.Logger.Warn("写模型增量事件失败", "taskId", taskID.String(), "count", len(evs), "err", err)
		}
	}
}
