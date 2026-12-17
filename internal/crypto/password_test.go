package crypto

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHashPasswordParams(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	// m=64MiB(65536 KiB), t=3, p=2（规格第 4.4 节）
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("哈希格式/参数错误: %s", h)
	}
	ok, err := VerifyPassword("correct horse battery", h)
	if err != nil || !ok {
		t.Fatalf("正确密码应验证通过: %v", err)
	}
	ok, err = VerifyPassword("wrong", h)
	if err != nil || ok {
		t.Fatalf("错误密码应失败: %v", err)
	}
	h2, _ := HashPassword("correct horse battery")
	if h2 == h {
		t.Fatal("盐必须随机")
	}
}

func TestVerifyPasswordRejectsMalformed(t *testing.T) {
	for _, s := range []string{"", "$argon2i$v=19$m=65536,t=3,p=2$AAAA$AAAA", "$argon2id$v=19$m=x$a$b", "plain"} {
		if _, err := VerifyPassword("x", s); err == nil {
			t.Errorf("%q 应报格式错误", s)
		}
	}
}

func TestVerifyPasswordHonorsStoredParams(t *testing.T) {
	// 以较小参数生成的旧哈希仍可验证，且 NeedsRehash 为真
	h := hashWith("pw", argonParams{memory: 1024, time: 1, threads: 1})
	ok, err := VerifyPassword("pw", h)
	if err != nil || !ok {
		t.Fatalf("应按存储的参数验证: %v", err)
	}
	if !NeedsRehash(h) {
		t.Fatal("参数低于规格时应需要重新哈希")
	}
	cur, _ := HashPassword("pw")
	if NeedsRehash(cur) {
		t.Fatal("当前参数不需要重新哈希")
	}
}

// BenchmarkVerifyPasswordParallel 复现登录风暴（性能本机基线 ADR-099）：大量并发校验密码时的单次耗时与内存。
func BenchmarkVerifyPasswordParallel(b *testing.B) {
	h, err := HashPassword("Perf-pass-2026")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetParallelism(16) // 16 × GOMAXPROCS 个并发登录
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if ok, _ := VerifyPassword("Perf-pass-2026", h); !ok {
				b.Error("校验失败")
			}
		}
	})
}

// BenchmarkVerifyPassword 是单次密码校验的耗时（argon2id m=64MiB, t=3, p=2）。
func BenchmarkVerifyPassword(b *testing.B) {
	h, err := HashPassword("Perf-pass-2026")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		_, _ = VerifyPassword("Perf-pass-2026", h)
	}
}

// argon2id 每次占用 64 MiB：并发计算数受限（不超过 argonSlots 的容量），登录风暴时排队而不是同时分配内存
// （本机基线中 200 个并发登录占满内存并换页，单次校验从约 0.1 秒升到 30 秒以上，ADR-099）。
func TestArgonConcurrencyLimited(t *testing.T) {
	var active, peak atomic.Int64
	var wg sync.WaitGroup
	for range 4 * cap(argonSlots) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			withArgonSlot(func() {
				a := active.Add(1)
				for {
					p := peak.Load()
					if a <= p || peak.CompareAndSwap(p, a) {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
				active.Add(-1)
			})
		}()
	}
	wg.Wait()
	if peak.Load() > int64(cap(argonSlots)) {
		t.Fatalf("并发 argon2 计算峰值 %d 超过上限 %d", peak.Load(), cap(argonSlots))
	}
	if cap(argonSlots) < 1 || cap(argonSlots) > max(1, runtime.GOMAXPROCS(0)/2) {
		t.Fatalf("上限 %d 应为 max(1, GOMAXPROCS/2)", cap(argonSlots))
	}
}
