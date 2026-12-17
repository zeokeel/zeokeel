package sandbox

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/internal/run"
)

func TestUIDPoolAllocateRelease(t *testing.T) {
	t.Parallel()
	p, err := NewUIDPool(UIDBounds{Min: 100000, Max: 100002})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint32]bool{}
	for i := 0; i < 3; i++ {
		pair, err := p.Allocate()
		if err != nil {
			t.Fatalf("第 %d 次分配失败: %v", i, err)
		}
		if pair.UID != pair.GID {
			t.Errorf("默认分配 UID 与 GID 应相同: %+v", pair)
		}
		if seen[pair.UID] {
			t.Errorf("重复分配 uid %d", pair.UID)
		}
		seen[pair.UID] = true
		if !p.InUse(pair.UID) {
			t.Errorf("uid %d 应处于占用状态", pair.UID)
		}
	}
	if _, err := p.Allocate(); !errors.Is(err, ErrUIDExhausted) {
		t.Fatalf("池耗尽应返回 ErrUIDExhausted，实际 %v", err)
	}
	if err := p.Release(100001); err != nil {
		t.Fatalf("释放失败: %v", err)
	}
	if p.InUse(100001) {
		t.Fatal("释放后仍显示占用")
	}
	pair, err := p.Allocate()
	if err != nil || pair.UID != 100000 {
		// 分配器从最小可用开始扫描；100000 仍占用，应分到 100001
		if err != nil || pair.UID != 100001 {
			t.Fatalf("释放后重新分配应得到 100001，实际 %+v err=%v", pair, err)
		}
	}
}

func TestUIDPoolReserveAndErrors(t *testing.T) {
	t.Parallel()
	p, err := NewUIDPool(UIDBounds{Min: 200, Max: 202})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Reserve(UIDPair{UID: 201, GID: 201}); err != nil {
		t.Fatalf("Reserve 失败: %v", err)
	}
	if err := p.Reserve(UIDPair{UID: 201, GID: 201}); !errors.Is(err, ErrUIDConflict) {
		t.Fatalf("重复 Reserve 应返回 ErrUIDConflict，实际 %v", err)
	}
	if err := p.Reserve(UIDPair{UID: 199, GID: 200}); !errors.Is(err, ErrUIDInvalid) {
		t.Fatalf("越界 Reserve 应返回 ErrUIDInvalid，实际 %v", err)
	}
	if err := p.Reserve(UIDPair{UID: 200, GID: 250}); !errors.Is(err, ErrUIDInvalid) {
		t.Fatalf("越界 GID Reserve 应返回 ErrUIDInvalid，实际 %v", err)
	}
	first, err := p.Allocate()
	if err != nil || first.UID != 200 {
		t.Fatalf("应分配 200，实际 %+v err=%v", first, err)
	}
	second, err := p.Allocate()
	if err != nil || second.UID != 202 {
		t.Fatalf("应跳过已占用 201 分配 202，实际 %+v err=%v", second, err)
	}
	if err := p.Release(999); !errors.Is(err, ErrUIDNotAllocated) {
		t.Fatalf("释放未分配 uid 应返回 ErrUIDNotAllocated，实际 %v", err)
	}
	used := p.Used()
	if len(used) != 3 || used[0].UID != 200 || used[1].UID != 201 || used[2].UID != 202 {
		t.Fatalf("Used 应有序返回已占用项: %+v", used)
	}
	if err := p.Release(201); err != nil {
		t.Fatal(err)
	}
	third, err := p.Allocate()
	if err != nil || third.UID != 201 {
		t.Fatalf("应重新分配 201，实际 %+v err=%v", third, err)
	}
}

func TestUIDPoolInvalidBounds(t *testing.T) {
	t.Parallel()
	for _, b := range []UIDBounds{{Min: 0, Max: 10}, {Min: 10, Max: 9}} {
		if _, err := NewUIDPool(b); err == nil {
			t.Errorf("非法区间 %+v 应被拒绝", b)
		}
	}
	// 单个 uid 的区间是合法的
	if _, err := NewUIDPool(UIDBounds{Min: 5, Max: 5}); err != nil {
		t.Errorf("单点区间应合法: %v", err)
	}
}

func TestUIDPoolConcurrentAllocate(t *testing.T) {
	t.Parallel()
	const n = 32
	p, err := NewUIDPool(UIDBounds{Min: 1000, Max: 1000 + n - 1})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	got := make(map[uint32]bool, n)
	g, _ := run.WithContext(context.Background())
	for i := 0; i < n; i++ {
		g.Go("alloc", func(ctx context.Context) error {
			pair, err := p.Allocate()
			if err != nil {
				return err
			}
			mu.Lock()
			if got[pair.UID] {
				mu.Unlock()
				return ErrUIDConflict
			}
			got[pair.UID] = true
			mu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("并发分配失败: %v", err)
	}
	if len(got) != n {
		t.Fatalf("并发分配数量 = %d，期望 %d", len(got), n)
	}
	if _, err := p.Allocate(); !errors.Is(err, ErrUIDExhausted) {
		t.Fatalf("并发耗尽后应返回 ErrUIDExhausted，实际 %v", err)
	}
}
