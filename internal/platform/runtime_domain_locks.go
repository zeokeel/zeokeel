package platform

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// runtimeExecLocks 是按运行时串行化执行的锁（评审 #4）：会话网络接入（EnsureRuntimeNetwork，按任务标签切换监听与
// veth/nft）、调用桥准备与沙箱执行必须在同一把锁内完成——否则同会话的后到任务会在前一任务执行中途拆掉其网络，
// 并把前者后续流量记到自己名下。沙箱层（sandbox.Manager）本就按运行时串行执行，这里把串行边界前移到网络接入之前。
// 等待可被 ctx 取消；无人持有/等待时回收条目，不随运行时数量泄漏。
type runtimeExecLocks struct {
	mu sync.Mutex
	m  map[uuid.UUID]*runtimeExecLockEntry
}

type runtimeExecLockEntry struct {
	ch   chan struct{}
	refs int
}

func newRuntimeExecLocks() *runtimeExecLocks {
	return &runtimeExecLocks{m: map[uuid.UUID]*runtimeExecLockEntry{}}
}

// lock 获取运行时执行锁；返回的 unlock 只能调用一次。
func (l *runtimeExecLocks) lock(ctx context.Context, id uuid.UUID) (func(), error) {
	l.mu.Lock()
	ent := l.m[id]
	if ent == nil {
		ent = &runtimeExecLockEntry{ch: make(chan struct{}, 1)}
		l.m[id] = ent
	}
	ent.refs++
	l.mu.Unlock()
	drop := func() {
		l.mu.Lock()
		ent.refs--
		if ent.refs == 0 {
			delete(l.m, id)
		}
		l.mu.Unlock()
	}
	select {
	case ent.ch <- struct{}{}:
		return func() { <-ent.ch; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

func (l *runtimeExecLocks) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}

// sharedRuntimeExecLocks 是进程内全部 Service 共用的执行锁（与 runtimeExecCancels 同为进程级：同一宿主上的沙箱资源是进程级的）。
var sharedRuntimeExecLocks = newRuntimeExecLocks()
