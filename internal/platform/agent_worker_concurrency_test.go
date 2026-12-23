package platform

import (
	"context"
	"testing"
)

// worker 每轮按 ConcurrencyFn 的当前值计算空余槽位：管理员改动同时执行数后不用重启（ADR-524）。
func TestAgentWorkerConcurrencyFollowsSetting(t *testing.T) {
	n := 3
	w := NewAgentWorker(nil, AgentWorkerOptions{ConcurrencyFn: func(context.Context) int { return n }})
	w.refreshConcurrency(context.Background())
	if got := w.freeSlots(); got != 3 {
		t.Fatalf("空余槽位 = %d，want 3", got)
	}
	w.inflight = 2
	n = 10
	w.refreshConcurrency(context.Background())
	if got := w.freeSlots(); got != 8 {
		t.Fatalf("调大后空余槽位 = %d，want 8", got)
	}
	n = 1 // 调小：已在执行的任务不打断，只是不再领取
	w.refreshConcurrency(context.Background())
	if got := w.freeSlots(); got != 0 {
		t.Fatalf("调小后空余槽位 = %d，want 0", got)
	}
	n = 0 // 读不到（返回 0）时保持上一次的值
	w.refreshConcurrency(context.Background())
	if w.concurrency() != 1 {
		t.Fatalf("读取失败时应保持上一次的值：%d", w.concurrency())
	}
}
