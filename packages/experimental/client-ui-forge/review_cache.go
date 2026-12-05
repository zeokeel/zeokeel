// Port of DSH packages/experimental/client-ui-forge/src/review-cache.ts:
// review reads of change requests kept in memory, bounded by age and size.

package clientuiforge

import (
	"encoding/json"
	"sync"

	"github.com/zeokeel/zeokeel/packages/experimental/forge"
)

type reviewEntry[T any] struct {
	// version is what the read was made at.
	version string
	read    T
	// readAt is epoch milliseconds of the read.
	readAt int64
	// bytes is the UTF-8 size of the read as JSON.
	bytes int
}

// ReviewCache keeps one read of one kind per change request, bounded by age and
// by the total UTF-8 size of the kept reads as JSON; the least recently read
// change request leaves first. A read that started before a drop or an amendment
// of any change request is not kept.
type ReviewCache[T any] struct {
	mu       sync.Mutex
	maxBytes int
	maxAgeMs int64
	entries  map[forge.ChangeRequestKey]*reviewEntry[T]
	order    []forge.ChangeRequestKey
	bytes    int
	// writes counts drops and amendments so far.
	writes int
}

// NewReviewCache builds a cache bounded by size and age.
func NewReviewCache[T any](maxBytes int, maxAgeMs int64) *ReviewCache[T] {
	return &ReviewCache[T]{maxBytes: maxBytes, maxAgeMs: maxAgeMs, entries: map[forge.ChangeRequestKey]*reviewEntry[T]{}}
}

// Get reads what is kept for a change request at a version while it is younger
// than the age limit, marking it the most recently read.
func (c *ReviewCache[T]) Get(key forge.ChangeRequestKey, version string, now int64) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	entry, ok := c.entries[key]
	if !ok || entry.version != version || now-entry.readAt >= c.maxAgeMs {
		return zero, false
	}
	c.touch(key)
	return entry.read, true
}

// Token names the cache's state when a read starts, for Set.
func (c *ReviewCache[T]) Token() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

// Set keeps a read in place of the change request's earlier one, then drops the
// least recently read change requests until the rest fit. A read whose token a
// drop or an amendment outdated is not kept.
func (c *ReviewCache[T]) Set(key forge.ChangeRequestKey, version string, read T, readAt int64, token int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if token != c.writes {
		return
	}
	c.keep(key, version, read, readAt)
}

// Drop forgets the read kept for a change request, and every read in flight,
// after a write changed it.
func (c *ReviewCache[T]) Drop(key forge.ChangeRequestKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
	c.forget(key)
}

// Amend applies a write whose effect on the read is known: a read kept at
// version becomes change(read) and keeps its age, and one kept at another
// version is forgotten.
func (c *ReviewCache[T]) Amend(key forge.ChangeRequestKey, version string, change func(T) T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
	entry, ok := c.entries[key]
	if !ok {
		return
	}
	if entry.version == version {
		c.keep(key, version, change(entry.read), entry.readAt)
	} else {
		c.forget(key)
	}
}

func (c *ReviewCache[T]) keep(key forge.ChangeRequestKey, version string, read T, readAt int64) {
	c.forget(key)
	encoded, err := json.Marshal(read)
	bytes := len(encoded)
	if err != nil {
		bytes = 0
	}
	if bytes > c.maxBytes {
		return
	}
	c.entries[key] = &reviewEntry[T]{version: version, read: read, readAt: readAt, bytes: bytes}
	c.order = append(c.order, key)
	c.bytes += bytes
	for c.bytes > c.maxBytes && len(c.order) > 0 {
		c.forget(c.order[0])
	}
}

func (c *ReviewCache[T]) touch(key forge.ChangeRequestKey) {
	for index, held := range c.order {
		if held == key {
			c.order = append(append(c.order[:index:index], c.order[index+1:]...), key)
			return
		}
	}
}

func (c *ReviewCache[T]) forget(key forge.ChangeRequestKey) {
	entry, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	c.bytes -= entry.bytes
	for index, held := range c.order {
		if held == key {
			c.order = append(c.order[:index:index], c.order[index+1:]...)
			return
		}
	}
}
