package platform

import (
	"container/list"
	"sync"
)

// lruCache 是并发安全、有容量上限的 LRU 缓存：超过 max 项时淘汰最久未使用的项。
// 进程内的包级缓存一律用它（或带其他淘汰方式），不得使用只增不删的 sync.Map / map。
type lruCache[K comparable, V any] struct {
	mu    sync.Mutex
	max   int
	ll    *list.List // 前端为最近使用
	items map[K]*list.Element
}

type lruEntry[K comparable, V any] struct {
	key K
	val V
}

// newLRUCache 创建上限为 n（≥ 1）项的缓存。
func newLRUCache[K comparable, V any](n int) *lruCache[K, V] {
	return &lruCache[K, V]{max: max(n, 1), ll: list.New(), items: map[K]*list.Element{}}
}

// Get 返回缓存值并把该项标记为最近使用。
func (c *lruCache[K, V]) Get(k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(*lruEntry[K, V]).val, true
}

// Put 写入（或覆盖）一项，超过上限时淘汰最久未使用的项。
func (c *lruCache[K, V]) Put(k K, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		el.Value.(*lruEntry[K, V]).val = v
		c.ll.MoveToFront(el)
		return
	}
	c.items[k] = c.ll.PushFront(&lruEntry[K, V]{key: k, val: v})
	for c.ll.Len() > c.max {
		old := c.ll.Back()
		c.ll.Remove(old)
		delete(c.items, old.Value.(*lruEntry[K, V]).key)
	}
}

// Delete 删除一项（不存在时无操作）。
func (c *lruCache[K, V]) Delete(k K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.ll.Remove(el)
		delete(c.items, k)
	}
}

// Len 返回当前项数。
func (c *lruCache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
