package run

import (
	"context"
	"errors"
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
