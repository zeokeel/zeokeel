// Go-only: per-goroutine re-entrancy detection.
//
// DSH detects a read that re-enters a registry (an inclusion cycle, a root
// reading ctx.tools) with a boolean flag, which is exact on JavaScript's
// single thread. Go registries are read concurrently by parallel tool calls,
// so the flag is kept per goroutine: only a nested read on the same
// goroutine counts as re-entry.

package tools

import (
	"bytes"
	"runtime"
	"strconv"
	"sync"
)

// reentryGuard records which goroutines are inside one guarded section.
type reentryGuard struct {
	mu     sync.Mutex
	active map[uint64]bool
}

// enter marks the current goroutine; ok is false when it is already inside.
func (g *reentryGuard) enter() (id uint64, ok bool) {
	id = goroutineID()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active[id] {
		return id, false
	}
	if g.active == nil {
		g.active = map[uint64]bool{}
	}
	g.active[id] = true
	return id, true
}

// inside reports whether the current goroutine is inside the section.
func (g *reentryGuard) inside() bool {
	id := goroutineID()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active[id]
}

func (g *reentryGuard) leave(id uint64) {
	g.mu.Lock()
	delete(g.active, id)
	g.mu.Unlock()
}

// goroutineID parses the current goroutine id from its stack header.
func goroutineID() uint64 {
	var buffer [64]byte
	n := runtime.Stack(buffer[:], false)
	header := bytes.TrimPrefix(buffer[:n], []byte("goroutine "))
	if index := bytes.IndexByte(header, ' '); index >= 0 {
		header = header[:index]
	}
	id, _ := strconv.ParseUint(string(header), 10, 64)
	return id
}
