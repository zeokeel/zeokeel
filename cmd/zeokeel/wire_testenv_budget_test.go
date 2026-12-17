package main

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// internal/schema/testenv 的 TestProvisionWithinPoolBudget 以产品默认值（default 队列每实例并发 8、迁移器连接池 4）
// 复现并守护 "锁占池连接导致互相等死"（ADR-034）；默认值改变时同步修改该测试。
func TestTestEnvLockBudget(t *testing.T) {
	if n := queue.DefaultConcurrency()[queue.QueueDefault]; n != 8 {
		t.Fatalf("default 队列默认并发 = %d，请同步修改 TestProvisionWithinPoolBudget", n)
	}
	if n := store.PoolLimitsFor(store.PoolSizes{}, 4, true).Migrator; n != 4 {
		t.Fatalf("迁移器连接池默认 = %d，请同步修改 TestProvisionWithinPoolBudget", n)
	}
}
