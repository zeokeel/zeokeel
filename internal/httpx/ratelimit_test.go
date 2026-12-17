package httpx

import (
	"net/netip"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// size 返回当前跟踪的 IP 条目数（仅测试使用；不向包外暴露 map）。
func (l *IPLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func TestIPLimiterAllowAndBurst(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewIPLimiter(rate.Every(time.Minute), 2)
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("192.0.2.2")
	steps := []struct {
		name       string
		ip         netip.Addr
		wantOK     bool
		sameWaitAs bool // 拒绝时等待时间应与上一步相同（证明未消耗令牌）
	}{
		{name: "第 1 次允许", ip: a, wantOK: true},
		{name: "第 2 次（突发内）允许", ip: a, wantOK: true},
		{name: "超出突发拒绝并给出等待时间", ip: a},
		{name: "被拒绝不消耗令牌", ip: a, sameWaitAs: true},
		{name: "不同 IP 独立计数", ip: b, wantOK: true},
		{name: "无效地址直接允许，不参与计数", ip: netip.Addr{}, wantOK: true},
	}
	var prevWait time.Duration
	for i, s := range steps {
		ok, wait := l.Allow(s.ip, now)
		if ok != s.wantOK {
			t.Fatalf("%s：ok = %v，期望 %v（wait=%v）", s.name, ok, s.wantOK, wait)
		}
		if s.wantOK {
			if wait != 0 {
				t.Fatalf("%s：允许时不应等待，实际 %v", s.name, wait)
			}
		} else {
			if wait <= 0 || wait > time.Minute {
				t.Fatalf("%s：拒绝时应给出 (0, 1m] 的等待时间，实际 %v", s.name, wait)
			}
			if s.sameWaitAs && i > 0 && wait != prevWait {
				t.Fatalf("%s：等待时间 %v 与上一步 %v 不同（被拒绝的请求不应消耗令牌）", s.name, wait, prevWait)
			}
			prevWait = wait
		}
	}
}

func TestIPLimiterRefill(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewIPLimiter(rate.Every(2*time.Second), 1)
	a := netip.MustParseAddr("192.0.2.1")
	if ok, _ := l.Allow(a, now); !ok {
		t.Fatal("首次应允许")
	}
	ok, wait := l.Allow(a, now.Add(time.Second))
	if ok || wait != time.Second {
		t.Fatalf("还差 1 秒：%v %v", ok, wait)
	}
	if ok, wait := l.Allow(a, now.Add(2*time.Second)); !ok || wait != 0 {
		t.Fatalf("满 2 秒应恢复：%v %v", ok, wait)
	}
	// 恢复后立刻再次消耗会重新进入等待。
	ok, wait = l.Allow(a, now.Add(2*time.Second))
	if ok || wait <= 0 {
		t.Fatalf("再次消耗后应等待：%v %v", ok, wait)
	}
}

func TestIPLimiterEntryCleanup(t *testing.T) {
	if DefaultMaxEntries != 10000 {
		t.Fatalf("DefaultMaxEntries = %d，期望 10000", DefaultMaxEntries)
	}
	now := time.Unix(1_700_000_000, 0)
	l := NewIPLimiter(rate.Every(time.Hour), 1)
	for i := 0; i < DefaultMaxEntries; i++ {
		ip := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		if ok, _ := l.Allow(ip, now); !ok {
			t.Fatalf("第 %d 个 IP 首次应允许", i)
		}
	}
	if got := l.size(); got != DefaultMaxEntries {
		t.Fatalf("应达到容量 %d，实际 %d", DefaultMaxEntries, got)
	}
	// 刚用完的桶未回满：此时容量已满但没有可安全删除的条目，不误删活跃计数。
	extra := netip.MustParseAddr("203.0.113.1")
	if ok, _ := l.Allow(extra, now); !ok {
		t.Fatal("新 IP 首次应允许")
	}
	if got := l.size(); got != DefaultMaxEntries+1 {
		t.Fatalf("无回满条目时应保留活跃条目，实际 %d", got)
	}
	// 两小时后全部桶回满；再插入新 IP 时清理回满条目。
	later := now.Add(2 * time.Hour)
	fresh := netip.MustParseAddr("203.0.113.2")
	if ok, _ := l.Allow(fresh, later); !ok {
		t.Fatalf("回满后新 IP 首次应允许: %v", later)
	}
	if got := l.size(); got != 1 {
		t.Fatalf("应清理回满条目后只剩新 IP，实际 %d", got)
	}
	// 被清理的旧 IP 视为新桶：可再次突发，随后立即受限。
	old := netip.MustParseAddr("10.0.0.1")
	if ok, _ := l.Allow(old, later); !ok {
		t.Fatal("被清理的 IP 应可重新消耗令牌")
	}
	if ok, wait := l.Allow(old, later); ok || wait <= 0 {
		t.Fatalf("重新建桶后再次请求应受限: %v %v", ok, wait)
	}
}
