package registry

import (
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 调用频率默认值（规格第 8.12 节，平台设置 ratelimit.read_rps / ratelimit.write_rps）。
const (
	DefaultReadRPS  = 20
	DefaultWriteRPS = 5
	burstFactor     = 2
	limiterIdleTTL  = 10 * time.Minute
	sweepEvery      = 4096 // 每处理这么多次调用清理一次空闲桶
)

type limiterKey struct {
	user   uuid.UUID
	client string
	write  bool
}

type limiterEntry struct {
	lim  *rate.Limiter
	last time.Time
}

// MemoryLimiter 是进程内令牌桶限流器：每用户每客户端分读、写两个桶，突发为速率的 2 倍（规格第 8.12 节）。
// heavy 类计入写桶。多实例部署时每个实例独立计数。
type MemoryLimiter struct {
	mu        sync.Mutex
	readRate  rate.Limit
	writeRate rate.Limit
	buckets   map[limiterKey]*limiterEntry
	calls     int
	now       func() time.Time
}

var _ RateLimiter = (*MemoryLimiter)(nil)

// NewMemoryLimiter 以每秒读、写次数创建限流器。
func NewMemoryLimiter(readRPS, writeRPS float64) *MemoryLimiter {
	return &MemoryLimiter{
		readRate: rate.Limit(readRPS), writeRate: rate.Limit(writeRPS),
		buckets: map[limiterKey]*limiterEntry{}, now: time.Now,
	}
}

func burst(r rate.Limit) int { return max(int(float64(r)*burstFactor), 1) }

// SetRates 修改速率（平台设置变更时调用），对已有桶立即生效。
func (l *MemoryLimiter) SetRates(readRPS, writeRPS float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readRate, l.writeRate = rate.Limit(readRPS), rate.Limit(writeRPS)
	now := l.now()
	for k, e := range l.buckets {
		r := l.rateFor(k.write)
		e.lim.SetLimitAt(now, r)
		e.lim.SetBurstAt(now, burst(r))
	}
}

func (l *MemoryLimiter) rateFor(write bool) rate.Limit {
	if write {
		return l.writeRate
	}
	return l.readRate
}

// Allow 消耗一个令牌；不足时返回需要等待的时间。
func (l *MemoryLimiter) Allow(p *contract.Principal, class contract.RateClass) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.calls++
	if l.calls%sweepEvery == 0 {
		l.sweepLocked(now)
	}
	k := limiterKey{user: p.UserID, client: p.ClientID, write: class != contract.RateRead}
	e, ok := l.buckets[k]
	if !ok {
		r := l.rateFor(k.write)
		e = &limiterEntry{lim: rate.NewLimiter(r, burst(r))}
		l.buckets[k] = e
	}
	e.last = now
	res := e.lim.ReserveN(now, 1)
	if !res.OK() {
		return false, time.Second
	}
	if d := res.DelayFrom(now); d > 0 {
		res.CancelAt(now)
		return false, d
	}
	return true, 0
}

// Sweep 清理空闲超过 10 分钟的桶。
func (l *MemoryLimiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepLocked(l.now())
}

func (l *MemoryLimiter) sweepLocked(now time.Time) {
	for k, e := range l.buckets {
		if now.Sub(e.last) > limiterIdleTTL {
			delete(l.buckets, k)
		}
	}
}

// Len 返回当前桶数。
func (l *MemoryLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
