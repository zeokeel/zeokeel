package queue

import (
	"math/rand/v2"
	"time"
)

// Backoff 返回第 attempts 次失败后的重试等待（第 11.1.2 节）：min(2^attempts 秒, 1 小时)；
// webhook 队列为 min(30 秒 × 2^attempts, 6 小时)（第 11.7 节）。jitter ∈ [0, 1) 按 0–20% 加抖动。
func Backoff(attempts int, queue string, jitter float64) time.Duration {
	unit, limit := time.Second, time.Hour
	if queue == QueueWebhook {
		unit, limit = 30*time.Second, 6*time.Hour
	}
	d := limit
	if attempts < 30 {
		if v := unit << max(attempts, 0); v < limit {
			d = v
		}
	}
	return d + time.Duration(float64(d)*0.2*jitter)
}

// RandomBackoff 是带随机抖动的 Backoff。
func RandomBackoff(attempts int, queue string) time.Duration {
	return Backoff(attempts, queue, rand.Float64())
}
