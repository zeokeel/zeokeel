package botweb

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeBots 是测试用的机器人后端。
type fakeBots struct {
	mu        sync.Mutex
	web       map[string]WebTarget
	mp        map[uuid.UUID]MPTarget
	answer    func(ctx context.Context, q Question, sink Sink) error
	questions []Question
	feedback  []int
	statuses  []string // "<status>:<原因>"
}

func newFakeBots() *fakeBots {
	return &fakeBots{web: map[string]WebTarget{}, mp: map[uuid.UUID]MPTarget{}}
}

func (f *fakeBots) WebByKey(_ context.Context, key string) (WebTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.web[key]
	if !ok {
		return t, ErrNotFound
	}
	return t, nil
}

func (f *fakeBots) MPChannel(_ context.Context, id uuid.UUID) (MPTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.mp[id]
	if !ok {
		return t, ErrNotFound
	}
	return t, nil
}

func (f *fakeBots) Answer(ctx context.Context, q Question, sink Sink) error {
	f.mu.Lock()
	f.questions = append(f.questions, q)
	fn := f.answer
	f.mu.Unlock()
	if fn == nil {
		sink.Done("默认回答", nil, uuid.New())
		return nil
	}
	return fn(ctx, q, sink)
}

func (f *fakeBots) Feedback(_ context.Context, botID, msgID uuid.UUID, v int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if msgID == uuid.Nil {
		return ErrNotFound
	}
	f.feedback = append(f.feedback, v)
	return nil
}

func (f *fakeBots) SetStatus(_ context.Context, _ uuid.UUID, status, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, status+":"+reason)
	return nil
}

func (f *fakeBots) qs() []Question {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Question(nil), f.questions...)
}

func (f *fakeBots) statusList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.statuses...)
}

func (f *fakeBots) lastStatus() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.statuses) == 0 {
		return ""
	}
	return f.statuses[len(f.statuses)-1]
}

// streamAnswer 分段输出 text，最后 Done。
func streamAnswer(text string, cites []Citation, id uuid.UUID) func(context.Context, Question, Sink) error {
	return func(_ context.Context, _ Question, sink Sink) error {
		rs := []rune(text)
		for i := 0; i < len(rs); i += 3 {
			sink.Delta(string(rs[i:min(i+3, len(rs))]))
		}
		sink.Done(text, cites, id)
		return nil
	}
}

func plainForTest(md string, limit, maxParts int) ([]string, bool) {
	md = strings.ReplaceAll(md, "**", "")
	var parts []string
	rs := []rune(md)
	for len(rs) > 0 && len(parts) < maxParts {
		n := min(limit, len(rs))
		parts = append(parts, string(rs[:n]))
		rs = rs[n:]
	}
	return parts, len(rs) > 0
}

func testOptions(b *fakeBots) Options {
	return Options{Bots: b, PlainText: plainForTest, PublicURL: "https://ai.example.com", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		BaseContext: context.Background(), MPFastWait: 300 * time.Millisecond}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
