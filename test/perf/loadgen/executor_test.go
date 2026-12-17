package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 恒定到达率（开放模型）：按速率发起迭代，与迭代耗时无关；VU 不够时按需增加到 maxVUs，再不够则丢弃并计数。
func TestConstantArrivalRate(t *testing.T) {
	r := newRegistry()
	var n atomic.Int64
	vus := map[int]bool{}
	var mu sync.Mutex
	err := constantArrivalRate(context.Background(), r, arrivalOpts{Rate: 200, Duration: 500 * time.Millisecond, PreVUs: 2, MaxVUs: 50},
		func(ctx context.Context, vu *vuState) {
			mu.Lock()
			vus[vu.ID] = true
			mu.Unlock()
			n.Add(1)
			time.Sleep(20 * time.Millisecond)
		})
	if err != nil {
		t.Fatal(err)
	}
	got := n.Load()
	if got < 80 || got > 110 {
		t.Errorf("迭代数 = %d，期望约 100", got)
	}
	if r.droppedCount() != 0 {
		t.Errorf("不应丢弃：%d", r.droppedCount())
	}
	if len(vus) <= 2 {
		t.Errorf("应按需增加 VU，实际 %d 个", len(vus))
	}
	for id := range vus {
		if id < 1 || id > 50 {
			t.Errorf("VU 编号越界：%d", id)
		}
	}
}

func TestConstantArrivalRateDrops(t *testing.T) {
	r := newRegistry()
	err := constantArrivalRate(context.Background(), r, arrivalOpts{Rate: 200, Duration: 300 * time.Millisecond, PreVUs: 1, MaxVUs: 2},
		func(ctx context.Context, vu *vuState) { time.Sleep(100 * time.Millisecond) })
	if err != nil {
		t.Fatal(err)
	}
	if r.droppedCount() < 40 {
		t.Errorf("VU 不足时应丢弃迭代，实际 %d", r.droppedCount())
	}
}

// VU 状态在同一 VU 的迭代之间保留（登录会话、本 VU 新建的记录）。
func TestVUStatePersists(t *testing.T) {
	r := newRegistry()
	var bad atomic.Int64
	_ = constantArrivalRate(context.Background(), r, arrivalOpts{Rate: 100, Duration: 200 * time.Millisecond, PreVUs: 3, MaxVUs: 3},
		func(ctx context.Context, vu *vuState) {
			if vu.Iter > 0 && vu.SID != "sid" {
				bad.Add(1)
			}
			vu.SID = "sid"
		})
	if bad.Load() != 0 {
		t.Errorf("VU 状态丢失 %d 次", bad.Load())
	}
}

// VU 模型（ramping-vus）：线性增加到 target，保持，结束时停止全部 VU；每个 VU 循环执行迭代。
func TestRampingVUs(t *testing.T) {
	r := newRegistry()
	var maxActive, active atomic.Int64
	start := time.Now()
	err := rampingVUs(context.Background(), r, rampOpts{Target: 10, Ramp: 100 * time.Millisecond, Hold: 200 * time.Millisecond},
		func(ctx context.Context, vu *vuState) {
			a := active.Add(1)
			for {
				m := maxActive.Load()
				if a <= m || maxActive.CompareAndSwap(m, a) {
					break
				}
			}
			sleepCtx(ctx, 10*time.Millisecond)
			active.Add(-1)
		})
	if err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el < 300*time.Millisecond || el > 2*time.Second {
		t.Errorf("用时 %v", el)
	}
	if maxActive.Load() != 10 {
		t.Errorf("最大并发 VU = %d，期望 10", maxActive.Load())
	}
	if r.iterationCount() < 50 {
		t.Errorf("迭代数 %d 过少", r.iterationCount())
	}
}

// Setup 在计时开始前对每个预分配的 VU 执行一次（预先登录，避免把登录的 argon2 开销计入读写场景）。
func TestConstantArrivalSetup(t *testing.T) {
	r := newRegistry()
	var setups atomic.Int64
	var unset atomic.Int64
	before := time.Now()
	err := constantArrivalRate(context.Background(), r, arrivalOpts{Rate: 100, Duration: 100 * time.Millisecond, PreVUs: 4, MaxVUs: 4,
		Setup: func(ctx context.Context, vu *vuState) {
			setups.Add(1)
			vu.SID = "pre"
			time.Sleep(50 * time.Millisecond)
		}},
		func(ctx context.Context, vu *vuState) {
			if vu.SID != "pre" {
				unset.Add(1)
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if setups.Load() != 4 || unset.Load() != 0 {
		t.Errorf("setup=%d 未预登录的迭代=%d", setups.Load(), unset.Load())
	}
	// 吞吐（rate）按计时开始之后的时长计算，不含 setup。
	if st := r.startedAt(); st.Sub(before) < 50*time.Millisecond {
		t.Errorf("计时起点 %v 应在 setup 之后", st.Sub(before))
	}
}
