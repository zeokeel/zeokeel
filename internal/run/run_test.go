package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestGroupReturnsFirstErrorAndCancels(t *testing.T) {
	g, ctx := WithContext(context.Background())
	boom := errors.New("boom")
	g.Go("fails", func(ctx context.Context) error { return boom })
	g.Go("waits", func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("not cancelled")
		}
	})
	if err := g.Wait(); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("ctx should be cancelled")
	}
}

func TestGroupRecoversPanic(t *testing.T) {
	g, _ := WithContext(context.Background())
	g.Go("panics", func(ctx context.Context) error { panic("x") })
	err := g.Wait()
	var pe *PanicError
	if !errors.As(err, &pe) || pe.Name != "panics" {
		t.Fatalf("got %v", err)
	}
}

func TestGoDetachedLogsError(t *testing.T) {
	done := make(chan error, 1)
	Go(context.Background(), "bg", func(ctx context.Context) error { return errors.New("e") }, func(name string, err error) { done <- err })
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want error")
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
}

// LogError 是 run.Go 的默认 onErr（ADR-474）：panic 与普通错误写 error 日志；ctx 取消 / 超时是正常退出，不记录。
func TestLogErrorSkipsCancellation(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	LogError("a", context.Canceled)
	LogError("b", fmt.Errorf("x: %w", context.DeadlineExceeded))
	if buf.Len() != 0 {
		t.Fatalf("取消不应记录: %s", buf.String())
	}
	LogError("c", errors.New("boom"))
	LogError("d", &PanicError{Name: "d", Value: "oops"})
	if s := buf.String(); !strings.Contains(s, "goroutine=c") || !strings.Contains(s, "goroutine=d") || !strings.Contains(s, "oops") {
		t.Fatalf("应记录错误与 panic: %s", s)
	}
}
