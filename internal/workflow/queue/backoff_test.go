package queue

import (
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	cases := []struct {
		attempts int
		queue    string
		jitter   float64
		want     time.Duration
	}{
		{1, QueueDefault, 0, 2 * time.Second},
		{3, QueueWorkflow, 0, 8 * time.Second},
		{3, QueueWorkflow, 0.5, 8*time.Second + 800*time.Millisecond},
		{12, QueueDefault, 0, time.Hour},       // 2^12 秒 > 1 小时
		{40, QueueDefault, 0, time.Hour},       // 不溢出
		{1, QueueWebhook, 0, 60 * time.Second}, // 30 秒 × 2^1
		{10, QueueWebhook, 0, 6 * time.Hour},   // 上限 6 小时
		{10, QueueWebhook, 0.999, 6*time.Hour + 71*time.Minute + 55*time.Second + 680*time.Millisecond},
	}
	for _, c := range cases {
		got := Backoff(c.attempts, c.queue, c.jitter)
		if got.Round(time.Millisecond) != c.want.Round(time.Millisecond) {
			t.Errorf("Backoff(%d,%s,%v) = %v, want %v", c.attempts, c.queue, c.jitter, got, c.want)
		}
	}
}

func TestBackoffJitterRange(t *testing.T) {
	for i := 0; i < 200; i++ {
		d := RandomBackoff(4, QueueDefault)
		if d < 16*time.Second || d > 16*time.Second*12/10 {
			t.Fatalf("抖动超出 0–20%%: %v", d)
		}
	}
}
