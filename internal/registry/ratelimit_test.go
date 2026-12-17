package registry

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestMemoryLimiterDefaultsAndBurst(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	l := NewMemoryLimiter(DefaultReadRPS, DefaultWriteRPS)
	l.now = func() time.Time { return now }
	p := uiP()
	// 写：5 次/秒，突发 2 倍 = 10
	for i := range 10 {
		if ok, _ := l.Allow(p, contract.RateWrite); !ok {
			t.Fatalf("第 %d 次写应当允许（突发 10）", i+1)
		}
	}
	ok, wait := l.Allow(p, contract.RateWrite)
	if ok || wait <= 0 || wait > 250*time.Millisecond {
		t.Fatalf("超出突发：ok=%v wait=%v", ok, wait)
	}
	// heavy 与 write 共用写桶
	if ok, _ := l.Allow(p, contract.RateHeavy); ok {
		t.Fatal("heavy 计入写额度")
	}
	// 读额度独立：20 次/秒，突发 40
	for i := range 40 {
		if ok, _ := l.Allow(p, contract.RateRead); !ok {
			t.Fatalf("第 %d 次读应当允许", i+1)
		}
	}
	if ok, _ := l.Allow(p, contract.RateRead); ok {
		t.Fatal("读超出突发")
	}
	// 按用户 + 客户端分桶
	other := uiP()
	other.ClientID = contract.ClientAssistant
	if ok, _ := l.Allow(other, contract.RateWrite); !ok {
		t.Fatal("不同客户端独立计数")
	}
	other = uiP()
	other.UserID = uuid.New()
	if ok, _ := l.Allow(other, contract.RateWrite); !ok {
		t.Fatal("不同用户独立计数")
	}
	// 时间流逝后恢复
	now = now.Add(time.Second)
	for range 5 {
		if ok, _ := l.Allow(p, contract.RateWrite); !ok {
			t.Fatal("1 秒后恢复 5 次")
		}
	}
}

func TestMemoryLimiterSetRates(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	l := NewMemoryLimiter(1, 1)
	l.now = func() time.Time { return now }
	p := uiP()
	l.Allow(p, contract.RateWrite)
	l.Allow(p, contract.RateWrite)
	if ok, _ := l.Allow(p, contract.RateWrite); ok {
		t.Fatal("突发 2")
	}
	l.SetRates(100, 100)
	now = now.Add(100 * time.Millisecond)
	if ok, _ := l.Allow(p, contract.RateWrite); !ok {
		t.Fatal("新速率作用于已有桶")
	}
}

func TestMemoryLimiterSweepsIdleBuckets(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	l := NewMemoryLimiter(10, 10)
	l.now = func() time.Time { return now }
	for range 5 {
		p := uiP()
		p.UserID = uuid.New()
		l.Allow(p, contract.RateRead)
	}
	if l.Len() != 5 {
		t.Fatal(l.Len())
	}
	now = now.Add(limiterIdleTTL + time.Second)
	l.Sweep()
	if l.Len() != 0 {
		t.Fatalf("空闲桶应当被清理: %d", l.Len())
	}
}
