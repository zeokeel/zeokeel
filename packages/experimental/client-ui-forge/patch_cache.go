// Port of DSH packages/experimental/client-ui-forge/src/patch-cache.ts:
// change request patches kept in memory with the repository attributes read
// beside them.

package clientuiforge

import (
	"sync"

	"github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// CachedPatch is one change request's patch and the root `.gitattributes`
// text at its head commit, empty without one.
type CachedPatch struct {
	Patch      string `json:"patch"`
	Attributes string `json:"attributes"`
}

type patchEntry struct {
	// version is the head commit and base branch the patch was read at.
	version string
	value   CachedPatch
	// bytes is the UTF-8 size of the patch and the attributes.
	bytes int
}

// PatchCache keeps one patch per change request, bounded by the total UTF-8
// size of the kept patches and their attributes; the least recently read patch
// leaves first.
type PatchCache struct {
	mu       sync.Mutex
	maxBytes int
	entries  map[forge.ChangeRequestKey]*patchEntry
	// order holds the keys from least to most recently read.
	order []forge.ChangeRequestKey
	bytes int
}

// NewPatchCache builds a cache that keeps at most maxBytes UTF-8 bytes.
func NewPatchCache(maxBytes int) *PatchCache {
	return &PatchCache{maxBytes: maxBytes, entries: map[forge.ChangeRequestKey]*patchEntry{}}
}

// Get reads the patch kept for a change request at a version, marking it the
// most recently read.
func (c *PatchCache) Get(key forge.ChangeRequestKey, version string) (CachedPatch, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || entry.version != version {
		return CachedPatch{}, false
	}
	c.touch(key)
	return entry.value, true
}

// Set keeps a patch in place of the change request's earlier one, then drops
// the least recently read patches until the rest fit within maxBytes.
func (c *PatchCache) Set(key forge.ChangeRequestKey, version string, value CachedPatch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(key)
	bytes := len(value.Patch) + len(value.Attributes)
	if bytes > c.maxBytes {
		return
	}
	c.entries[key] = &patchEntry{version: version, value: value, bytes: bytes}
	c.order = append(c.order, key)
	c.bytes += bytes
	for c.bytes > c.maxBytes && len(c.order) > 0 {
		oldest := c.order[0]
		c.remove(oldest)
	}
}

func (c *PatchCache) touch(key forge.ChangeRequestKey) {
	for index, held := range c.order {
		if held == key {
			c.order = append(append(c.order[:index:index], c.order[index+1:]...), key)
			return
		}
	}
}

func (c *PatchCache) remove(key forge.ChangeRequestKey) {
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
