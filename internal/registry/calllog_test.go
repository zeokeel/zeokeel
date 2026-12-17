package registry

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

type memSink struct {
	mu      sync.Mutex
	batches [][]CallLogEntry
	fail    bool
}

func (s *memSink) WriteCallLogs(_ context.Context, es []CallLogEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("写入失败")
	}
	s.batches = append(s.batches, append([]CallLogEntry(nil), es...))
	return nil
}

func (s *memSink) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, b := range s.batches {
		n += len(b)
	}
	return n
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startLog(t *testing.T, a *AsyncCallLog) (context.CancelFunc, *run.Group) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	g, gctx := run.WithContext(ctx)
	g.Go("calllog", a.Run)
	_ = gctx
	return cancel, g
}

func TestAsyncCallLogBatchSize(t *testing.T) {
	sink := &memSink{}
	a := NewAsyncCallLog(sink, AsyncCallLogOptions{BatchSize: 3, Interval: time.Hour})
	cancel, g := startLog(t, a)
	for range 7 {
		a.LogCall(CallLogEntry{CapabilityID: "x"})
	}
	waitFor(t, func() bool { return sink.total() >= 6 })
	cancel()
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if sink.total() != 7 {
		t.Fatalf("退出时写出剩余: %d", sink.total())
	}
	for _, b := range sink.batches {
		if len(b) > 3 {
			t.Fatal("批大小")
		}
	}
}

func TestAsyncCallLogInterval(t *testing.T) {
	sink := &memSink{}
	a := NewAsyncCallLog(sink, AsyncCallLogOptions{BatchSize: 500, Interval: 10 * time.Millisecond})
	cancel, g := startLog(t, a)
	defer func() { cancel(); _ = g.Wait() }()
	a.LogCall(CallLogEntry{CapabilityID: "x"})
	waitFor(t, func() bool { return sink.total() == 1 })
}

func TestAsyncCallLogDropsWhenFull(t *testing.T) {
	a := NewAsyncCallLog(&memSink{}, AsyncCallLogOptions{Buffer: 2})
	for range 5 {
		a.LogCall(CallLogEntry{}) // 未运行：缓冲满后丢弃，不阻塞
	}
	if a.Dropped() != 3 {
		t.Fatalf("dropped %d", a.Dropped())
	}
}

func TestAsyncCallLogSinkError(t *testing.T) {
	sink := &memSink{fail: true}
	var mu sync.Mutex
	var errs []error
	a := NewAsyncCallLog(sink, AsyncCallLogOptions{BatchSize: 1, OnError: func(err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}})
	cancel, g := startLog(t, a)
	a.LogCall(CallLogEntry{})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(errs) == 1 })
	sink.mu.Lock()
	sink.fail = false
	sink.mu.Unlock()
	a.LogCall(CallLogEntry{})
	waitFor(t, func() bool { return sink.total() == 1 })
	cancel()
	if err := g.Wait(); err != nil {
		t.Fatal("写入失败不终止")
	}
}

func TestAsyncCallLogDefaults(t *testing.T) {
	a := NewAsyncCallLog(&memSink{}, AsyncCallLogOptions{})
	if a.opts.BatchSize != 500 || a.opts.Interval != time.Second || cap(a.ch) != 10000 || a.opts.OnError == nil {
		t.Fatalf("%+v", a.opts)
	}
}
