package botweb

import (
	"testing"
	"time"
)

func TestWindowLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(3, time.Minute, func() time.Time { return now })
	for i := range 3 {
		if ok, _ := l.allow("a"); !ok {
			t.Fatalf("第 %d 次应允许", i+1)
		}
	}
	ok, wait := l.allow("a")
	if ok || wait <= 0 || wait > time.Minute {
		t.Fatalf("第 4 次应拒绝并给出等待时间：%v %v", ok, wait)
	}
	if ok, _ := l.allow("b"); !ok {
		t.Fatal("不同访客互不影响")
	}
	now = now.Add(61 * time.Second)
	if ok, _ := l.allow("a"); !ok {
		t.Fatal("一分钟后应恢复")
	}
	// 过期的键会被清理，不会无限增长
	for i := range 5000 {
		l.allow(string(rune('a'+i%26)) + time.Duration(i).String())
	}
	now = now.Add(2 * time.Minute)
	l.allow("z")
	if n := l.size(); n > 10 {
		t.Fatalf("过期的键应被清理，剩 %d 个", n)
	}
}
