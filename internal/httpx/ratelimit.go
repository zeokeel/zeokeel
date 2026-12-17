package httpx

import (
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// DefaultMaxEntries 是 IPLimiter 默认最多跟踪的 IP 条目数；达到上限时先清理已回满 burst 的条目。
const DefaultMaxEntries = 10000

// IPLimiter 是按 IP 的令牌桶集合（进程内计数，多实例各自计数；规格第 16.1 节）。
// 每个 IP 对应一个独立的 rate.Limiter，突发上限为 burst、速率为 limit。
// 必须用 NewIPLimiter 创建；并发安全。
type IPLimiter struct {
	mu         sync.Mutex
	limit      rate.Limit
	burst      int
	maxEntries int
	entries    map[netip.Addr]*rate.Limiter
}

// NewIPLimiter 创建按 IP 的令牌桶集合：每个 IP 独立计数，限制为 limit、突发为 burst。
func NewIPLimiter(limit rate.Limit, burst int) *IPLimiter {
	return &IPLimiter{limit: limit, burst: burst, maxEntries: DefaultMaxEntries, entries: map[netip.Addr]*rate.Limiter{}}
}

// Allow 尝试消耗 ip 的一个令牌。ip 无效（零值）时直接允许（不限流）。
// 不允许时返回 false 与需要等待的时间；被拒绝的请求不会消耗令牌（ReserveN 后 CancelAt）。
// 条目数达到上限时，先清理桶已回满（TokensAt(now) >= burst）的条目：
// 其状态与新建等价，可以安全删除；若此时没有可清理的条目，则不误删活跃计数。
func (l *IPLimiter) Allow(ip netip.Addr, now time.Time) (bool, time.Duration) {
	if !ip.IsValid() {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	lim, ok := l.entries[ip]
	if !ok {
		if len(l.entries) >= l.maxEntries {
			for k, v := range l.entries {
				if v.TokensAt(now) >= float64(l.burst) {
					delete(l.entries, k)
				}
			}
		}
		lim = rate.NewLimiter(l.limit, l.burst)
		l.entries[ip] = lim
	}
	r := lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}
