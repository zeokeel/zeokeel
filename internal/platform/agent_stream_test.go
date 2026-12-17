package platform

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type streamRecorder struct {
	mu      sync.Mutex
	batches [][]agentStreamEvent
	block   chan struct{} // 非 nil 时每批写出前等待（模拟数据库变慢）
}

func (r *streamRecorder) emit(_ context.Context, evs []agentStreamEvent) {
	if r.block != nil {
		<-r.block
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := append([]agentStreamEvent(nil), evs...)
	r.batches = append(r.batches, cp)
}

func (r *streamRecorder) all() []agentStreamEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []agentStreamEvent
	for _, b := range r.batches {
		out = append(out, b...)
	}
	return out
}

func joinStream(evs []agentStreamEvent, typ string) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev.Type == typ {
			b.WriteString(ev.Payload["text"].(string))
		}
	}
	return b.String()
}

// 读流回调只写内存：写出（数据库）阻塞时 Text 不阻塞；放行后一次合并写出（ADR-326）。
func TestAgentTurnStreamDoesNotBlockReader(t *testing.T) {
	rec := &streamRecorder{block: make(chan struct{})}
	s := startAgentTurnStream(context.Background(), 7, rec.emit, 10*time.Millisecond, 4)
	start := time.Now()
	for i := 0; i < 2000; i++ {
		s.Text("字")
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("写出阻塞时读流回调不应被阻塞：用时 %v", d)
	}
	close(rec.block)
	s.Close()
	evs := rec.all()
	if got := joinStream(evs, TaskEventAssistantDelta); got != strings.Repeat("字", 2000) {
		t.Fatalf("增量应完整写出：%d 字", utf8.RuneCountInString(got))
	}
	if len(rec.batches) > 20 {
		t.Fatalf("写出变慢时应合并成少数几批，实际 %d 批", len(rec.batches))
	}
	for i, ev := range evs {
		if ev.Payload["seq"] != 7 || ev.Payload["index"] != i {
			t.Fatalf("第 %d 条事件 seq/index 不对：%v", i, ev.Payload)
		}
	}
}

// 思考与正文分事件；同一批里思考在前；index 各自从 0 递增；Close 等最后一批写完且幂等。
func TestAgentTurnStreamThinkingAndText(t *testing.T) {
	rec := &streamRecorder{}
	s := startAgentTurnStream(context.Background(), 3, rec.emit, time.Hour, 1<<20)
	s.Thinking("先想")
	s.Text("答")
	s.Thinking("再想")
	s.Text("案")
	s.Close()
	s.Close()
	s.Text("关闭后忽略")
	evs := rec.all()
	if len(rec.batches) != 1 || len(evs) != 2 {
		t.Fatalf("应一批两条事件：%+v", rec.batches)
	}
	if evs[0].Type != TaskEventAssistantThinkingDelta || evs[0].Payload["text"] != "先想再想" || evs[0].Payload["index"] != 0 {
		t.Fatalf("思考事件不对：%+v", evs[0])
	}
	if evs[1].Type != TaskEventAssistantDelta || evs[1].Payload["text"] != "答案" || evs[1].Payload["index"] != 0 {
		t.Fatalf("正文事件不对：%+v", evs[1])
	}
}

// 按间隔写出：不必等到 Close。
func TestAgentTurnStreamFlushesOnInterval(t *testing.T) {
	rec := &streamRecorder{}
	s := startAgentTurnStream(context.Background(), 1, rec.emit, 20*time.Millisecond, 1<<20)
	defer s.Close()
	s.Text("你好")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if joinStream(rec.all(), TaskEventAssistantDelta) == "你好" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("应按间隔写出增量")
}

// 思考每回合最多 16KB，超出时最后一条带 truncated 且只标一次；单条事件不超过 16KB 且不截断 UTF-8。
func TestAgentTurnStreamLimits(t *testing.T) {
	rec := &streamRecorder{}
	s := startAgentTurnStream(context.Background(), 1, rec.emit, time.Hour, 1<<30)
	big := strings.Repeat("思", 15000) // 45000 字节
	s.Text(big)
	s.Thinking(big)
	s.Thinking("更多")
	s.Close()
	evs := rec.all()
	if got := joinStream(evs, TaskEventAssistantDelta); got != big {
		t.Fatal("正文不限总量，应完整写出")
	}
	think := joinStream(evs, TaskEventAssistantThinkingDelta)
	if len(think) > agentThinkingMaxBytes || len(think) < agentThinkingMaxBytes-4 {
		t.Fatalf("思考外送应截在 %d 字节附近：%d", agentThinkingMaxBytes, len(think))
	}
	truncated := 0
	for _, ev := range evs {
		text := ev.Payload["text"].(string)
		if len(text) > agentStreamEventMaxBytes || !utf8.ValidString(text) {
			t.Fatalf("单条事件过大或截断了 UTF-8：%d", len(text))
		}
		if ev.Payload["truncated"] == true {
			truncated++
		}
	}
	if truncated != 1 {
		t.Fatalf("truncated 应只标一次：%d", truncated)
	}
}
