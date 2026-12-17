package botchannel

import (
	"container/list"
	"sync"
	"time"
)

// seenSet 记录最近处理过的消息 ID（内存去重，ADR-399）：超过容量淘汰最旧的，超过时长视为没见过。
type seenSet struct {
	mu    sync.Mutex
	limit int
	ttl   time.Duration
	now   func() time.Time
	order *list.List // 元素为 seenEntry，最旧的在前
	index map[string]*list.Element
}

type seenEntry struct {
	id string
	at time.Time
}

func newSeenSet(limit int, ttl time.Duration, now func() time.Time) *seenSet {
	return &seenSet{limit: limit, ttl: ttl, now: now, order: list.New(), index: map[string]*list.Element{}}
}

// add 记录 id；之前（时长内）见过时返回 false。
func (s *seenSet) add(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for e := s.order.Front(); e != nil; e = s.order.Front() { // 清理过期的
		en := e.Value.(seenEntry)
		if now.Sub(en.at) <= s.ttl {
			break
		}
		s.order.Remove(e)
		delete(s.index, en.id)
	}
	if _, ok := s.index[id]; ok {
		return false
	}
	s.index[id] = s.order.PushBack(seenEntry{id: id, at: now})
	for s.order.Len() > s.limit {
		e := s.order.Front()
		s.order.Remove(e)
		delete(s.index, e.Value.(seenEntry).id)
	}
	return true
}
